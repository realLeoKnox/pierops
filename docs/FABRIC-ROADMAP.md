# PierOps Fabric · 栈桥网络

**WireGuard 私有网络编排子系统｜开发规划书**

| 文档属性 | 内容 |
|---|---|
| 项目 | PierOps / 栈桥 |
| 文档编号 | PO-FABRIC-PLAN-001 |
| 版本 | v0.1 · 规划基线 |
| 日期 | 2026-11-28 |
| 状态 | 设计草案，待项目维护者确认；非现有功能声明 |
| 建议归档路径 | `docs/FABRIC-ROADMAP.md` |
| 前置里程碑 | P6 受控 Docker 写操作实机验收 |

**核心决策**：在现有 PierOps Hub / Agent 架构上新增 Fabric 子系统，复用身份、授权、操作票据和审计；独立最小特权网络执行组件管理原生 WireGuard。Hub 不承载业务流量，节点私钥默认不出本机。

**阅读对象**：项目维护者、后续开发 Agent、测试及部署人员。本文是实施边界和验收基线，不是直接部署命令，也不授权自动修改生产节点。

## 01 / 项目定位与范围

### 1.1 背景与目标

PierOps 当前定位为单组织、自托管、Agent 主动连接 Hub 的轻量可控运维平台。Fabric 将节点监控、受控运维与私有网络编排结合，使维护者能够在统一控制台建立和维护跨地域 WireGuard 网络，而非手工管理所有节点的配置文件。

首个应用场景为新加坡 OVH PVE 源站与香港等地区边缘 VPS 的私有回源；新加坡独立 WG LXC 可作为数据平面核心候选节点。其余地域、节点数量和 IP 地址均为规划参数，不能视为已部署资产。

### 1.2 与现有基线的关系

| 现有能力 | Fabric 的使用方式 |
|---|---|
| Hub / Agent、HTTPS/WSS、节点 UUID | 复用注册、状态上报和操作通道；不额外暴露节点管理端口 |
| M1 授权、M2 本地约束 | 新增精确网络动作与节点范围；保留本地独立拒绝权 |
| P2 Ed25519 票据 | 复用签名、会话绑定、有效期、参数摘要及防重放机制 |
| P4/P6 Docker 适配器 | 参考结构化操作、能力上报、派发和结果关联模式 |
| P5 审计与运维工作台 | 增加网络状态、变更计划、结果及回滚记录 |

仓库 README 与 ROADMAP 的最新记录显示 P0–P5 已完成相应阶段，P6 已实现并通过本机验证，尚待 Debian 13 实机验收。部分历史文档段落仍保留早期状态；以实际源码、测试及最新开发日志为准。

### 1.3 范围约束

- 第一阶段限定 Linux（优先 Debian 13、amd64/arm64）、单组织、单 Hub、少量 VPS；先 IPv4 星型，地址模型预留 IPv6。
- 不自研 WireGuard 加密协议，不替换 Linux 内核数据平面，不将 Fabric 作为全量 VPN 流量代理。
- 不在首版引入 NAT 穿透中继、动态路由协议、跨租户、多平台客户端或自动接管既有网络；Gateway、双核心和复杂拓扑后置。
- 不改变既有监控、文件、终端、Docker 的默认授权；未启用 Fabric 的旧 Agent 仍可正常监控。

## 02 / 总体架构与信任边界

```mermaid
flowchart TB
  U[Web 管理控制台] -->|HTTPS| H[PierOps Hub: Fabric 控制平面]
  H --- S[授权 / IPAM / 期望状态 / 审计]
  A1[香港 Agent] -.->|HTTPS/WSS 主动连接| H
  A2[新加坡 Agent] -.->|HTTPS/WSS 主动连接| H
  A3[其他地域 Agent] -.->|HTTPS/WSS 主动连接| H
  A1 --> N1[本地 net-helper]
  A2 --> N2[本地 net-helper]
  A3 --> N3[本地 net-helper]
  N1 --> W1[WireGuard 边缘]
  N2 --> W2[WireGuard 核心]
  N3 --> W3[WireGuard 边缘]
  W1 <-->|加密业务流量| W2
  W3 <-->|加密业务流量| W2
```

*图 1：控制平面与数据平面分离。虚线为 Agent 主动建立的控制链路，实线为本地执行或业务连接。*

| 组件 | 职责与禁止事项 |
|---|---|
| Hub / Fabric | IPAM、拓扑计算、策略编译、版本管理、授权与签发；不持有 WG 私钥、不管理宿主机路由、不转发业务流量 |
| Agent | 主动连接、报告状态、验证票据、转交受限结构化请求；不因 Fabric 获取额外系统网络特权 |
| net-helper | 本地校验、接口/Peer/路由/防火墙操作、密钥保管、持久化与回滚；不开放通用 Shell 或远程网络 API |
| WireGuard 内核 | 传输与加密；Hub 离线时保留最近已提交配置，持续转发 |

管理通道应独立于受管 Overlay；不能将 PierOps 自身的生存依赖于正在修改的隧道。Hub Docker 容器保持无 `CAP_NET_ADMIN`、无 Docker socket、无宿主机网络控制接口。控制链路使用 TLS，不能把节点连接成功等同于授权。

## 03 / 网络模型与拓扑

```mermaid
flowchart LR
  H[香港边缘 / 10.66.1.1] <-->|WG| S[新加坡核心 / 10.66.0.1]
  J[日本边缘 / 10.66.2.1] <-->|WG| S
  O[其他边缘 / 10.66.3.1] <-->|WG| S
  S -->|受控转发| B[业务网段 / 源站]
```

*图 2：首版 Hub-and-Spoke 示例；`10.66.0.0/16` 为候选地址池，实际使用前必须检查冲突。*

### 3.1 地址、链路与路由

| 模型 | 规划约束 |
|---|---|
| Network | 独立 UUID、名称、地址池、拓扑类型、状态及版本；名称非安全身份 |
| Node / Membership | 复用节点 UUID；同一节点可加入多个网络，每个 membership 独立接口、公钥和地址 |
| IPAM | 事务分配、数据库唯一约束、预留/释放/隔离期；检查现存 LAN、容器、VPN 和重叠路由 |
| Peer | 明确本地与远端 membership、远端公钥、Endpoint、AllowedIPs、Keepalive；禁止未授权前缀 |
| Route | 显式目标前缀、下一跳/出接口、表与优先级；默认不接受 `0.0.0.0/0` 或 `::/0` |
| ACL | 默认拒绝受管网络中未允许的转发与服务访问；用 nftables 等独立规则实现 L3/L4 策略 |

WireGuard 的 AllowedIPs 同时参与发送侧 Peer 选择与接收侧源地址校验，并非完整端口 ACL。一个接口中对多个 Peer 的重叠 AllowedIPs 必须被规划器拒绝或按已验证的显式设计处理；不将同一目标前缀直接交给多个 Peer 来实现故障切换。普通成员默认使用 `/32`（IPv6 后续使用 `/128`）的主机地址/路由语义，业务子网通告须显式批准。

### 3.2 演进

星型先行；再支持部分网状、全网状与分层星型。双核心应使用独立接口或明确的路由选择机制，并验证路由收敛、回程和环路；不承诺无损切换。LXC 场景须验证目标网络命名空间、宿主机 WireGuard 支持与权限边界，不能直接假定所有非特权容器可用。

## 04 / 模块、数据与协议设计

### 4.1 推荐模块边界（拟议，非当前目录）

```text
hub/internal/fabric/         domain, ipam, topology, policy, store, reconcile
hub/web/fabric/              REST API、授权入口、独立管理 UI
hub/web/agent/               复用 PrepareOperation / Dispatch / CanControl
hub/protocol/v2/             Fabric typed request / result / ticket mapping
agent/protocol/v2/           同步协议结构与验证逻辑
agent/server/                Fabric 请求处理与状态上报
agent/internal/wireguard/    受限调用、公开状态过滤
net-helper/                  独立二进制、Unix socket、特权执行与恢复
docs/                       FABRIC-ROADMAP、FABRIC、FABRIC-SECURITY
```

保持当前 Hub/Agent 双 Go Module 工作区；helper 可先作为 Agent module 中独立 `cmd` 产物，再按依赖边界决定是否独立 module。候选实现：`wgctrl-go` 或经审查的 WireGuard 配置接口、Netlink、nftables；依赖版本、内核兼容性和许可证在 P7/P8 验证，不在本规划中锁死。

### 4.2 建议持久化对象

| 对象 | 关键字段 / 不变量 |
|---|---|
| fabric_networks | UUID、CIDR、拓扑、desired_revision、状态 |
| fabric_memberships | network_id、node_uuid、interface、IP、public_key；组合唯一 |
| fabric_ip_allocations | network_id、address、owner、state；地址唯一、事务分配 |
| fabric_links / policies | 两端成员、端点、允许前缀；ACL 源/目标/协议/端口 |
| fabric_revisions | revision、parent、canonical_digest、不可变计划、操作者 |
| fabric_operations | operation_id、revision、目标、阶段、结果、失败原因、时间 |
| fabric_observed | 节点上报版本、握手、计数器、探测状态、采集时间 |

私钥不存 Hub 数据库；不将原始 WG 配置文件、令牌、私钥、预共享密钥或完整 Netlink 返回结构写入审计。表名仅为建议，迁移需兼容现有数据库备份、恢复及升级路径。

### 4.3 协议规则

复用现有 `protocol/v2` 双端目录，明确动作映射、版本、能力声明和严格参数 schema；拒绝未知字段/动作、超长请求、非法前缀和不匹配节点。保持旧 Agent 兼容监控；`make protocol-check` 及双端回归必须通过。网络变更使用不可变计划摘要与幂等 operation ID；票据 nonce 与持久化操作 ID 不可混用。

## 05 / API、交互与声明式管理

### 5.1 建议 API（以现有认证与响应格式为准）

| 方法及路径（前缀 `/api/admin/fabric`） | 作用 |
|---|---|
| `GET /networks`、`GET /networks/:id` | 网络、成员及状态（按授权过滤） |
| `POST /networks` | 创建网络定义；不直接执行配置 |
| `POST /networks/:id/plans` | 基于指定 revision 生成差异、风险和受影响节点 |
| `POST /plans/:id/apply` | 二次确认计划摘要；签发各节点操作 |
| `GET /operations/:id` | 读取执行状态、失败与回滚结果 |
| `POST /networks/:id/rollback` | 生成反向变更计划，重新授权和确认 |
| `GET /nodes/:uuid/status` | 只读发现、受管接口和最新观测 |

第一版建议由 owner 管理全网拓扑；后续委派 operator 需对全部受影响节点授权，并防止网络聚合查询泄露未授权节点信息。API 路径、状态码及限流由实际路由设计确认。建议 UI 沿用独立自研页面模式，避免修改未确认可再分发的上游前端源码。

### 5.2 期望状态示例（非可执行配置）

```yaml
network:
  name: global-backbone
  ipv4: 10.66.0.0/16
  topology: hub-spoke
  members:
    - node: sg-core-01
      role: core
    - node: hk-edge-01
      role: edge
      connect_to: sg-core-01
  policy:
    default: deny
    allow:
      - from: hk-edge-01
        to: sg-core-01
        protocol: tcp
        ports: [443]
```

节点名称在保存时解析为 UUID；实际数据包含公钥、端点、路由与版本。规划器输出目标节点的规范化差异与风险提示，不接受任意命令、任意文件路径或 nftables 脚本。UI 显示拓扑、期望/实际版本、状态更新时间、操作进度和回滚结果；握手新鲜度、Agent 在线状态和主动探测状态应分别展示，不能将空闲 Peer 误判为故障。

## 06 / 安全模型与最小特权

```mermaid
flowchart LR
  H[Hub: RBAC + Ed25519] -.->|签名结构化请求| A[Agent: 票据 + 本地策略]
  A -->|Unix socket| N[net-helper: 独立校验]
  N --> K[内核 WireGuard / 路由 / nftables]
  N --- P[(本地密钥与恢复状态)]
```

*图 3：授权链与最小特权执行。helper 不提供远程通用命令入口。*

### 6.1 权限及密钥

- 建议动作：`network.read`、`network.interface.write`、`network.peer.write`、`network.route.write`、`network.acl.write`、`network.key.rotate`。多动作计划应检查全部动作与全部受影响节点；不能仅以 `network.write` 绕过细粒度授权。
- Agent 能力默认关闭，由本机配置启用（建议分 `enable_network_read`、接口/Peer、路由、ACL、轮换开关）；Hub 不得远程扩大本地策略。统一敏感操作总开关的映射在 P7 设计时确认。
- Hub 复用现有 Ed25519 v2 票据（当前有效期 90 秒、绑定节点 UUID、动作/方法、参数摘要、操作者、进程会话及请求 ID）。断线重派重新授权、签发新票据；已提交状态不依赖票据持续有效。
- WG 私钥由 helper 本地生成，权限 `0600`，仅返回公钥及脱敏状态。不得把私钥暴露给 Agent 文件/命令接口、日志、备份或报告。节点备份由本地管理员单独管理。WireGuard 密钥与 Hub Ed25519 签名密钥用途独立。
- helper 以独立受限身份运行，只授必要能力（通常包括 `CAP_NET_ADMIN`）；预创建受限密钥/状态目录。以 Unix socket 权限及 peer credentials 限定调用者，并独立验证签名、目标、动作和本地白名单；重放/会话绑定须有可信同步与持久化边界。不可假定能力位等同于只可管理单一接口。

### 6.2 网络边界

限定专属接口名、允许网段、路由表、规则优先级及独立 nftables 表/链；首版禁止默认路由、管理通道、现有接口、防火墙全局清空和系统级任意参数修改。helper 不暴露任意命令/脚本、任意 Netlink 请求或通用文件读取。若部署允许，使用独立 LXC/网络命名空间进一步收窄影响范围。

节点私钥不上 Hub 只能降低密钥泄露风险；不能消除被攻陷 Hub 发布恶意 Peer、ACL 或公钥替换的风险。高敏感核心应本地固定允许的远端公钥/前缀，或要求独立审批，并有带外应急撤权流程。

## 07 / 状态协调、变更与故障恢复

```mermaid
flowchart LR
  D[Draft] --> P[Plan / Preview]
  P --> A[Authorized]
  A --> V[Staged / Validated]
  V --> T[Applied pending confirm]
  T --> C[Committed]
  V --> F[Rejected / Failed]
  T -->|超时或探测失败| R[Local rollback]
  R --> F
```

*图 4：节点变更状态机。全网计划的聚合状态由各节点结果计算。*

### 7.1 正常流程

1. Hub 读取当前 revision 与新鲜观测数据，计算 canonical plan，检测地址、端点、路由、ACL 和权限冲突；任何目标无权时不派发。
2. 管理者预览差异及受影响节点，确认 plan ID、摘要和基线版本；Hub 签发短期票据。并发更新通过 revision CAS 或网络级互斥拒绝旧计划。
3. helper 在本机验证边界并保存最近有效配置及恢复日志；按安全顺序应用专属配置，标记待确认。先布置必要的拒绝规则，再开放明确允许流量。
4. 通过独立控制链路上报实际状态，按计划探测必要业务路径；成功后 Hub 发出经签名的 commit 指令。提交时持久化生效版本；观察结果不等于授权。
5. 不成功、确认超时或进程异常时，helper 本地回滚。Hub 将未知、部分成功、失败、已回滚分别展示，不能以请求超时断言未执行。

### 7.2 恢复语义

配置变更跨多个内核子系统和多个节点，不能宣称具有全局原子性。首版采用分阶段执行、逐节点事务日志与补偿机制；若部分节点已提交，协调器生成反向计划并重新授权。节点待提交状态须有持久化期限，重启后确定恢复路径；恢复失败应进入隔离/人工干预状态，禁止无界重试。

Hub 离线保持已提交配置；若离线前正处于待确认状态，按节点本地期限回滚。已建立的隧道不会因 Hub 授权撤销自动断开，撤权需要在线配置更新或带外处理。禁止无限期自动重试过期或已撤权操作；恢复连接后读取状态并重新规划。初版建议人工确认每次写变更，自动协调仅用于已批准计划和限定重试，避免误修改手工接口。

## 08 / 分阶段开发路线与验收（一）

前置门槛：完成 P6 Debian 13 实机验收并记录版本、测试结果和缺陷；不将网络模块混入未关闭的 Docker 写操作整改。每阶段独立提交，文档与代码同批更新。

### P7 — Fabric Discovery / 只读发现

**目标**：沿用现有 Docker 只读链路模式，增加 `network.read` 与本地 opt-in；采集接口、公钥、Peer 数、握手、端点、流量计数及时间戳。对既有 WG 只读观察，不接管，不获取或返回私钥。

**验收**：无 WireGuard、无权限、无 Peer 等状态可区分；授权跨节点拒绝；查询无写入副作用；私钥/PSK 在 JSON、日志、审计、错误路径均不可见；旧 Agent 监控回归；拓扑 UI 区分计划、实际、未知状态。明确实现读取 WG 状态所需特权，不因“只读”给主 Agent 广泛权限。

### P8 — Fabric Foundation / 执行与地址基础

**目标**：独立 helper、本地密钥生成、IPAM、专属接口、受限路由表、配置版本与本地恢复机制。只允许隔离测试环境内的基础操作，默认关闭写能力。

**验收**：重复/并发 IP 分配不冲突；非法地址、接口、路由、伪造票据及重放全部拒绝；helper socket 非授权用户无法操作；私钥权限正确；不修改默认路由与现有 WG；模拟 helper 崩溃/重启、确认超时、Hub 断线后可恢复。写入前必须具备可验证的本地回滚及最小防火墙保护。

### P9 — Fabric Orchestration / 自动组网

**目标**：先实现声明式 IPv4 星型、双向 Peer 配置、计划预览、版本 CAS、分阶段执行和协调；在隔离测试后逐步验证香港—新加坡真实链路。网状拓扑在星型验收后按需加入。

**验收**：三个测试节点由空网络自动组网；授权范围外不可转发；重复 apply 幂等；并发计划拒绝旧版本；单端失败、断线、重启、部分提交可追踪并恢复；Hub 离线后已提交业务继续；管理连接不依赖受管接口。完整 ACL 尚未就绪前，限制在隔离环境和明确允许的测试流量。

## 09 / 分阶段开发路线与验收（二）

### P10 — Fabric Security / 安全策略与隔离

**目标**：细粒度 ACL、跨网络隔离、子网通告授权、密钥轮换、完整恢复和威胁模型复核；建立明确的写操作生产上线门槛。

**验收**：默认拒绝、允许的端口/协议、跨网络访问、错误 AllowedIPs、伪造源地址、未授权路由等有正反测试；不覆盖宿主现有防火墙；密钥轮换考虑同一接口单本地私钥约束，明确允许的中断与撤销窗口；失联节点撤权有告警及带外处置；Hub 签名密钥轮换与备份恢复演练通过。

### P11 — Fabric Routing / 多核心与复杂拓扑

**目标**：部分/全网状与分层星型、区域网关、链路主动探测及双核心选择。根据需求加入独立接口、路由表和明确的切换策略；动态路由协议另行评估。

**验收**：链路故障、抖动、恢复、非对称路由、重复前缀、路由环路、MTU 与 IPv4/IPv6 兼容性测试；定义切换成功与收敛时间的测试目标；无振荡；独立管理链路不受影响。IPv6 作为独立交付项验收，不默认宣称已支持。

### P12 — Fabric Gateway / 可选服务发布

**目标**：受控 L4 转发、私有业务服务发布、边缘回源编排；根据业务需求选择 TLS 透传、TLS 终止加密回源或 mTLS。Gateway 单独授权和审计，不等同于网络 ACL。

**验收**：默认不暴露服务、来源/目标/端口校验、无任意 SSRF 转发、TLS 证书校验失败即拒绝、服务撤销/回滚；若边缘终止 TLS，应明确边缘节点仍可见明文，mTLS 不消除终止节点信任风险。源站业务及 PVE 管理端口不得因发布规则意外暴露。

P7–P12 是建议编号，并非现有仓库承诺。每阶段依赖前一阶段安全关口通过，P10 未完成不得宣称通用生产级网络写能力。暂不承诺时间表；依据实际开发、审计和实机测试结果调整。

## 10 / 威胁模型、测试与交付约束

### 10.1 核心威胁及处置

| 威胁 | 设计对策及剩余风险 |
|---|---|
| Hub 数据库/token 泄露 | 签名私钥独立保存，WG 私钥本地；token 泄露仍需吊销和审查伪造报告 |
| Hub 完全失陷 | 本机接口/前缀/公钥约束、独立审批、带外撤权；合法签名不代表业务安全 |
| 节点或 Agent 失陷 | 节点间默认拒绝、限定前缀、撤销节点公钥；被攻陷节点自身无法由 Hub 保证安全 |
| 配置重放/并发冲突 | 票据 nonce、进程会话、版本 CAS、持久化 operation ID、过期拒绝 |
| 配置错误/网络自锁 | 管理链路隔离、预检、带外访问、超时回滚及人工恢复 |
| 信息泄露/拒绝服务 | 脱敏白名单、采集频率与负载上限、请求大小限制、审计与限流 |

### 10.2 测试矩阵

| 层级 | 最低要求 |
|---|---|
| 单元 | IPAM 事务、前缀重叠、拓扑与 ACL 编译、状态机、输入边界 |
| 协议/授权 | 旧 Agent、缺能力、错节点/签名/动作、参数篡改、重放、撤权重连 |
| Linux 集成 | network namespace 或隔离 VM 中创建接口、配置 Peer、路由与 nftables；抓包验证策略 |
| 故障注入 | Hub/Agent/helper 重启、丢失结果、应用中断、断线、错误路由、回滚失败 |
| 实机 | Debian 13 amd64/arm64 按实际可用环境验证；PVE LXC 专项；香港/新加坡链路与业务回源 |
| CI / 发布 | `make test`、`make vet`、`make fmt-check`、`make protocol-check`、`make vuln`；按需新增特权集成任务 |

### 10.3 完成定义

每个阶段必须具有：代码与测试提交、可复现测试记录、能力及兼容性说明、部署/回滚文档、安全审查和未完成事项。禁止将生产凭据、密钥、数据库、真实配置快照、未经许可前端资源提交公开 Git。文档中的测试计划不代表已经运行，结果应区分通过、失败、跳过及未验证。

## 11 / 开发者交接与未决事项

### 11.1 实施工作约定

- 先阅读仓库 `AGENTS.md`，再检查当前分支、最新 DEVLOG、ROADMAP、实际源码及测试；不要假定本规划的路径、权限和协议已经存在。
- 建立独立开发分支与隔离测试环境；保持 P6 和既有运维功能回归。优先实现 P7，只读能力通过后再提出 P8 设计评审；不在一个提交中完成 P7–P12。
- 每阶段同步更新 `docs/DEVLOG.md`、`docs/ROADMAP.md` 以及实施中的 `docs/FABRIC.md`、`docs/FABRIC-SECURITY.md`。后两者建议分别记录架构/API/部署和威胁模型/权限/恢复。
- 如实际源码与本文不符，先记录差异并提出变更原因、影响和验收办法；不得为迎合文档而绕过已有安全机制。

### 11.2 需确认的设计决策

| 事项 | 当前建议 / 需验证 |
|---|---|
| 首版平台与地址 | Debian 13、IPv4、星型；10.66.0.0/16 仅候选，现场核查冲突 |
| helper 信任和部署 | 独立服务 + Unix socket；精确能力、票据验证与本地恢复需专项设计 |
| 网络隔离方式 | 受管接口/路由表/nftables；是否使用命名空间或 VRF 待实测 |
| 安全提交机制 | 人工确认、版本 CAS、本地超时；期限、探测与补偿规则待确定 |
| 密钥轮换 | 本地生成，Hub 仅公钥；双端切换、应急撤权和恢复流程待演练 |
| UI 与 API | 独立页面、沿用授权入口；路径与 schema 在 P7/P8 固化 |
| 后续功能 | IPv6、双核心、NAT 穿透、动态路由、Gateway 各自评估，不抢占首版 |

### 11.3 基线参考（仓库 main 分支，2026-11-28 阅读）

- [README.md](https://github.com/realLeoKnox/pierops/blob/main/README.md)、[ARCHITECTURE.md](https://github.com/realLeoKnox/pierops/blob/main/docs/ARCHITECTURE.md)、[ROADMAP.md](https://github.com/realLeoKnox/pierops/blob/main/docs/ROADMAP.md)
- [AGENT-POLICY.md](https://github.com/realLeoKnox/pierops/blob/main/docs/AGENT-POLICY.md)、[ACCESS.md](https://github.com/realLeoKnox/pierops/blob/main/docs/ACCESS.md)
- [hub/web/agent/operations.go](https://github.com/realLeoKnox/pierops/blob/main/hub/web/agent/operations.go)、[hub/web/docker/client.go](https://github.com/realLeoKnox/pierops/blob/main/hub/web/docker/client.go)、[agent/server/docker.go](https://github.com/realLeoKnox/pierops/blob/main/agent/server/docker.go)

本文根据已读取的仓库文档与部分关键代码制定，未修改仓库、未执行构建、未进行 Fabric 实机测试；引用链接指向可变 main 分支，开发启动时应记录准确 commit SHA。所有新增目录、API、地址与里程碑均为规划提案。

**最终原则：产品统一、模块化实现、最小特权执行、独立数据平面、可验证的安全变更。**
