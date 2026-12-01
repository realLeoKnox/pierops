# PierOps Identity · 栈桥节点身份

**安全注册、双向认证与自动化交付子系统｜开发规划书**

| 文档属性 | 内容 |
|---|---|
| 项目 | PierOps / 栈桥 |
| 文档编号 | PO-IDENTITY-PLAN-001 |
| 版本 | v0.1 · 规划基线 |
| 日期 | 2026-11-28 |
| 状态 | 设计提案，待维护者确认；非现有功能声明 |
| 建议归档路径 | `docs/IDENTITY-ROADMAP.md` |
| 前置阶段 | P10.1 Fabric 集成验收与安全加固（建议） |
| 关联文档 | `docs/FABRIC-ROADMAP.md`、`docs/ROADMAP.md` |

**核心决策**：以一次性注册凭证建立初始信任，以节点独立证书和 TLS 1.3 mTLS 建立长期控制通道，以签名配置与现有 Ed25519 操作票据保证授权。节点 TLS / WireGuard 私钥在本地生成，Hub 不能远程扩大本地权限。

**阅读对象**：项目维护者、开发 Agent、测试及部署人员。本文件为后续实施与验收基线，不是直接部署命令，不授权修改现有生产节点或仓库。

## 2026-11-29 框架推进补充（最新）

负责人现已要求继续推进后续框架：P10.5-A 配置草稿/能力预演与 P10.6-A 安装计划命令已建立，正式签名配置应用、安装执行器和签名发布仍未完成。实现顺序与模块边界见 [PROVISIONING](PROVISIONING.md) 和 [DELIVERY](DELIVERY.md)。下方待审查停止说明保留为历史记录，不覆盖本次授权范围。P10.4 单节点升级结果见 [实机验收](ACCEPTANCE-2026-11-29.md)。

## 2026-11-29 实施状态补充（此前）

本文主体保留为规划基线。P10.2、P10.3 及独立安全收尾已有代码与验证；P10.4 的正式 mTLS、续期/换钥/连接撤权、原 UUID 迁移和 Identity Center 已实现，最新代码与远端验证边界见 [阶段交接](P10.4-HANDOFF.md)、[MTLS.md](MTLS.md) 和 DEVLOG 050 起记录。P10.5/P10.6 尚未实现，等待负责人及独立审查，不从本规划文字自动推断为现有功能或授权后续开发。原提案中的早期失败/待验收状态不是当前 CI 结论。

## 01 / 项目背景与范围

### 1.1 当前基线

依据本轮此前读取的 `main` 提交 `6ff777e`（2026-11-28）、README、ROADMAP、FABRIC、FABRIC-SECURITY、DEVLOG 039 与关键源码：PierOps 已具备 Hub / Agent 主动连接、节点 UUID、Token、RBAC、Ed25519 v2 操作票据、本地能力开关、审计、Fabric IPAM、星型编排与独立 `pierops-net-helper`。P7–P10 已有单 Agent Debian 13 实机记录；多节点数据平面验收仍待完成。此前核查 GitHub CI 的全量 Test 阶段失败；进入新阶段前须确认已恢复，不将历史状态当作实时结论。

现有手工配置 Agent Token、节点 UUID、Hub 票据公钥、服务及 helper 本地策略的方式，随着 VPS 数量增长会增加误配与凭据泄露风险。Identity 子系统应把这些重复操作收敛为一次本地安装及自动注册。

### 1.2 目标与非目标

| 目标 | 设计约束 |
|---|---|
| 一次安装，自动注册 | 节点仅需可信安装包、Hub 地址及短期注册凭证；敏感凭证不进入命令行、日志 |
| 节点独立身份 | 每节点独立客户端证书与私钥；证书绑定不可变 UUID，不以主机名作为认证依据 |
| 安全配置下发 | mTLS + 有版本的签名配置；仅授权目标节点读取；本地策略独立拒绝 |
| 自动续期与撤销 | 不回退长期 Token；过期须重新注册；撤销主动切断会话 |
| 兼容现有系统 | 保留 v2 业务协议、RBAC、票据、Fabric 数据平面；渐进迁移 |

首版限定单组织、自托管、Linux amd64/arm64（优先 Debian 13）。不自研密码协议、不实现完整 SPIFFE/SPIRE 或 EST 服务、不要求 TPM、多租户或跨 Hub CA 联邦、不自动接管现有 WireGuard 网络。不在本阶段开放任意远程 root 命令、无审查自动更新或全局 Secret Vault。

## 02 / 总体架构与信任边界

```mermaid
flowchart TB
    U[管理员浏览器] -->|HTTPS / 登录 / 2FA| W[Web Listener]
    A[Agent 安装程序] -->|HTTPS / 一次性凭证 / CSR| E[Enrollment Listener]
    N[已注册 Agent] <-->|TLS 1.3 mTLS / HTTPS WSS| M[mTLS Listener]
    subgraph H[Hub]
      W --> I[Identity / RBAC / Audit]
      E --> C[Issuing CA / Enrollment]
      M --> I
      I --> P[Provisioning / Ticket Signer]
    end
    R[离线 Root CA] -.签发.-> C
    N -->|Unix Socket / 签名票据| X[Net-helper]
    X --> D[WireGuard / ip / nftables]
```

图 1：控制入口、机器身份与数据平面边界。Hub 不持有节点私钥，不转发 Fabric 业务流量。

### 2.1 接入面

| 入口（示例） | 认证与用途 |
|---|---|
| `ops.example.com` | 浏览器 HTTPS、用户会话、2FA；管理与审批 |
| `enroll.example.com` | 可信 HTTPS，仅注册接口；短期单次凭证、限流 |
| `agent.example.com` | 专用 TLS 1.3 mTLS listener；节点上报、WSS、续期、配置 |
| GitHub Releases | 发布包及签名清单；安装器独立验证 |

Agent 长期接入必须由 Hub 本身终止 TLS 并验证客户端证书；外部负载均衡使用 TCP/TLS passthrough。禁止直接信任 `X-Client-Cert` 等可伪造 HTTP Header。Web 管理端可继续常规反代；注册端推荐直连或可信反代，初始信任根须独立认证。若共用服务器，按 listener / SNI 明确隔离，不允许从 Web/旧 Token 入口绕过 mTLS。Hub 容器不授予 `NET_ADMIN`、不挂载 Docker socket。

### 2.2 身份与授权分层

mTLS 认证机器，RBAC 认证操作者权限，Ed25519 票据认证单次操作，Agent Local Policy 决定执行上限，Net-helper 再独立验证特权操作。认证成功不等于操作获权；配置下发也不是本地提权入口。已运行的 WireGuard 数据平面不依赖 Hub 在线。

## 03 / PKI 设计与密钥生命周期

```mermaid
flowchart TB
    R[离线 Root CA] --> C[在线 Issuing CA]
    C --> A[Agent A / ClientAuth]
    C --> B[Agent B / ClientAuth]
    C --> D[Agent C / ClientAuth]
    S[Hub 服务端证书 / ServerAuth] -. 独立服务器信任链 .-> A
    T[独立 Ed25519 票据签名密钥] -.签名操作.-> A
```

图 2：节点签发链与服务端证书、业务签名密钥隔离。各节点本地持有自身 TLS 私钥。

| 参数 | 建议初始值（可调整） |
|---|---|
| 协议 | TLS 1.3；禁止敏感接口 0-RTT、禁止跳过证书验证 |
| 节点密钥 | Ed25519；本机安全随机生成 |
| 密钥交换 | Go 默认安全组，兼容时优先 X25519MLKEM768；不强制不兼容组 |
| Root / Issuing CA | 10 年 / 1 年；签发有效期不得超过上级 CA |
| Agent 证书 | 72 小时；约生命周期过半续期，带随机抖动、指数退避 |
| 注册凭证 | 256 bit 随机秘密，15 分钟，单次使用 |
| 节点证书 | URI SAN 唯一 UUID、ClientAuth EKU、唯一序列号 |
| 信任与文件 | 私钥 `0600`、目录 `0700`；原子写入，避免进入日志和普通备份 |

URI SAN 可采用 `spiffe://pierops.internal/node/<uuid>` 风格，信任域由维护者配置；不宣称完整 SPIFFE 兼容。Hub 自行构造证书 SAN、EKU、序列号与有效期，不照搬 CSR 的请求扩展。校验 CSR 签名及算法，拒绝 CA 证书请求与未经授权的身份。节点 TLS 私钥与 WireGuard 私钥、Hub 票据私钥互不复用。

离线 Root 仅用于签发/轮换 Issuing CA；在线签发私钥与数据库分开存储、最小文件权限、备份加密，优先支持外部签发器作为后续扩展。服务端使用公开可信证书或预置私有 CA。客户端 CA 与服务器 CA 分离；不得把随注册响应返回的未知 CA 直接当作引导信任根。

## 04 / 首次注册与一键安装

```mermaid
sequenceDiagram
    participant U as 管理员
    participant A as Agent 安装器
    participant H as Hub
    U->>H: 创建注册凭证与节点意图
    U->>A: 可信安装包 + Hub 地址 + 单次凭证
    A->>A: 校验服务端信任 / 本地生成 TLS 密钥与 CSR
    A->>H: HTTPS 注册请求（凭证、CSR、请求 ID）
    H->>H: 原子消费凭证、绑定 UUID、签发证书
    H-->>A: 证书链、UUID、信任及接入配置
    A->>H: TLS 1.3 mTLS 连接并确认注册
    H-->>A: 已签名期望配置 / 票据公钥
    A->>A: 本地校验权限并启动服务
```

图 3：先建立可信 HTTPS 引导，再切换 mTLS。注册凭证不是长期节点身份。

### 4.1 凭证与并发

管理员创建预绑定 UUID 或节点意图的凭证，限制有效期、使用次数与允许的初始配置。数据库仅存凭证摘要（高熵秘密 SHA-256 或服务端 HMAC）、状态和有效期；原值只展示一次。消费与身份绑定应在事务中原子完成；并发兑换只能成功一次。签发/数据库失败须有明确状态，不能留下可用但无归属证书。

为处理响应丢失，允许在短恢复窗口内使用原请求 ID、同一 CSR 指纹并证明持有同一私钥取回已签发证书；禁止更换公钥后重用凭证。若无法安全恢复，则废弃待确认身份、吊销证书并签发新凭证。凭证泄漏仍可能抢先注册，敏感节点可要求管理员核对公钥指纹后激活。限流、审计、失败信息最小化。

### 4.2 安装器行为

示例命令（拟议 CLI，非现有命令）：

```sh
sudo pierops-agent install \
  --hub https://enroll.example.com \
  --enroll-code-stdin
```

先下载并验证签名的安装器/二进制，再运行；不推荐 `curl | sudo bash`。交互输入或受保护文件描述符传入注册凭证，不放 argv、环境变量、URL、Shell 历史、systemd 参数。安装器检测架构、发行版、依赖、已有服务，展示本地能力及路径确认；默认只监控。Fabric 可选安装 helper 与 `wireguard-tools`、`iproute2`、`nftables`。重复安装须识别已有身份、不重注册、不覆盖本地策略；失败清理临时文件，保留明确恢复路径。

## 05 / mTLS 通信与身份状态机

| 状态 | 允许行为与转换 |
|---|---|
| pending | 凭证待消费；不允许业务操作 |
| issued | 已签发、待 mTLS 持钥确认；仅注册确认 |
| active | 证书、节点状态及本地策略均有效；允许授权业务 |
| suspended | 暂停连接/续期/操作；管理员审核后恢复 |
| revoked | 永久撤销该证书或节点身份；关闭会话；需明确重新注册 |
| expired | 无有效证书；不得以长期 Token 恢复敏感操作 |

### 5.1 连接校验

Go TLS listener 使用 `RequireAndVerifyClientCert` 与专用 Client CA 信任池；检查链、时间、ClientAuth EKU、URI SAN、证书序列号、登记公钥及节点状态。服务端从已验证证书解析 UUID，任何 JSON、URL、旧 Token 的 UUID 必须与连接身份匹配。WS、HTTP pull、文件流、结果回包及续期接口均走统一认证上下文；不依赖客户端自报身份。

证书吊销须在握手、续期、每次敏感派发及回包处理时检查，主动关闭当前连接、清除能力缓存与待派发操作。对长期 WSS 设置证书到期截止时间；连接不能因握手成功无限存活。首版禁用 Agent listener 会话恢复或证明恢复路径同样执行身份状态检查。Hub 重启重新装载撤销记录，不能因缓存失效放行。

### 5.2 自动续期与轮换

Agent 在证书剩余约 36 小时时，使用仍有效的 mTLS 身份提交新 CSR，优先重新生成 TLS 私钥。Hub 复核身份、冻结状态和签发限额，签发新证书；Agent 原子写入新一代文件，成功建立新连接后退役旧证书及旧私钥。允许短且可配置的重叠窗口，旧序列号在切换确认后撤销。失败保留仍有效旧证书并告警；过期不得关闭验证或回退 Token。CA 轮换先经可信签名信任包分发新链、验证双链窗口，再退役旧链；根 CA 失陷须带外重新建立信任。

mTLS 撤销与 Fabric Peer 撤权是两个独立动作。冻结控制面不自动切断既有 WG 流量；可在管理员确认后发起 Fabric 撤权编排，并提供失联节点带外处置指引。

## 06 / 安全配置与敏感信息交付

| 信息 | 生成及交付方式 |
|---|---|
| 节点 UUID / 客户端证书 | Hub 生成 UUID、签发证书；可信 HTTPS 注册返回 |
| TLS 私钥 | Agent 本地生成；不上传、不由 Hub 下发 |
| WireGuard 私钥 | Net-helper 本地生成；不离开节点 |
| Hub 票据公钥、配置签名公钥 | 引导阶段认证并固定；轮换采用预先验证的签名信任包 |
| CA 公钥链 | 可信引导/授权信任包；非秘密但必须防篡改 |
| Hub CA/票据/配置签名私钥 | 独立保护；不下发 Agent，不相互复用 |
| Peer 公钥、IPAM、路由、ACL | Hub 计算、授权后签名下发；本地校验 |
| 可选 WG PSK、短期服务凭证 | 仅对授权节点经 mTLS 交付；独立用途、版本及过期策略 |

mTLS 提供传输保护，不提供 Hub 数据库或节点落盘保护。PSK 功能暂列扩展：按 Peer 对生成独立随机 PSK、双方协调轮换；Hub 如需保留，应采用独立密钥加密存储、审计不含原值、节点文件最小权限。不得以明文配置文件、日志、环境变量、普通审计表或 Git 分发。若非必要，第一版不启用 PSK 与通用秘密下发。

### 6.1 期望配置与本地策略分离

Remote Desired State 包含节点名称/分组、监控参数、允许的功能意图、网络成员关系及版本。Local Security Policy 包含本地能力上限、执行 UID、允许目录、接口/CIDR/路由表白名单。有效能力 = Hub 授权 ∩ 节点本地策略 ∩ 当前运行环境支持；Hub 可收紧但不得扩大本地权限。能力扩大只经本机管理员明确确认并记录。

配置采用独立签名域（建议 `pierops-config-v1`）、规范化序列化、目标 UUID、配置版本、摘要、签发时间及有效期（区分持续状态与短期命令）。Agent 校验签名、目标、字段白名单与版本单调性；持久记录最后接受版本，重放/跨节点/未知关键字段拒绝。配置版本回退必须以新的签名 revision 表达，不能直接接受历史低版本。原子落盘，失败保留 last-known-good，回报应用状态与脱敏原因。敏感写操作继续使用现有 90 秒 Ed25519 单次票据，不用配置签名绕过执行授权。

## 07 / 模块、接口与存储建议

保留双 Go Module（`hub/` 与 `agent/`）、现有 v2 JSON-RPC 与 `agent.fabric` 链路。先复用 Go `crypto/tls`、`crypto/x509`、`crypto/ed25519`，不自创协议。新增目录建议：

```text
hub/internal/{pki,enrollment,identity,provisioning}/
hub/web/{enrollment,identity}/
agent/internal/{identity,enrollment,transport,provisioning}/
agent/cmd/install/           # 或扩展现有 cmd
agent/cmd/net-helper/        # 复用现有特权边界
scripts/install-agent.sh    # 薄引导器，可选
packaging/agent/            # 安装配置、服务模板
```

| 拟议 API（路径待定） | 认证 / 行为 |
|---|---|
| `POST /api/admin/identity/enrollments` | owner + 2FA；生成凭证与节点意图 |
| `POST /api/enrollment/v1/register` | 可信 HTTPS + 一次性凭证；CSR 注册 |
| `POST /api/agent/v1/identity/confirm` | mTLS；持钥确认 |
| `POST /api/agent/v1/identity/renew` | mTLS；提交新 CSR |
| `GET /api/agent/v1/config` | mTLS；仅本节点配置 |
| `POST /api/agent/v1/config/status` | mTLS；确认 revision、结果、错误 |
| `POST /api/admin/identity/nodes/:uuid/revoke` | owner + 2FA；撤销并断开会话 |

持久模型建议：`enrollment_grants`（凭证摘要、意图、过期、消费状态、CSR 指纹）、`node_identities`（UUID、状态、信任域、激活时间）、`node_certificates`（序列号、公钥指纹、有效期、撤销原因）、`node_config_revisions`（目标、revision、摘要、签名与确认状态）、`identity_audits`（操作者/节点、事件、结果）。秘密数据不混入普通配置与审计。数据库迁移先备份、支持旧 Agent 继续监控；禁止以主机名合并身份。证书公钥和序列号唯一性、跨节点访问、并发 CAS 与失败恢复须测试。

## 08 / 兼容迁移、安装与发布

### 8.1 旧 Token 渐进退出

先发布兼容 Hub，保留隔离的旧 Token 入口，仅允许基础监控与受控迁移；不要让旧 Token 直接兑换任意新身份。管理员为已有 UUID 创建一次性迁移凭证，节点本地安装新版、生成密钥并完成 mTLS 确认后，将该 UUID 标为 `mtls_only`，原 Token 作废并关闭旧会话。迁移需防止两个身份同时接管一个 UUID。

不自动降级：mTLS 失败只告警和退避；需要回滚二进制时保留已迁移身份、使用支持 mTLS 的上一个可信版本，不重新开放旧 Token。暂未迁移的节点明确标注 legacy、不可获得敏感配置/操作票据。全部节点迁移后关闭 legacy 入口并审计清理遗留凭据。兼容行为与破坏性变化需写入升级说明。

### 8.2 可信发布与系统服务

复用现有 Linux amd64/arm64 GitHub Release 流程，增加签名发布清单（版本、平台、SHA-256、文件名、构建来源），安装器预置独立可信发布公钥；同一下载源的 `SHA256SUMS` 只能验证完整性，不能单独证明来源。发布签名私钥不与 CA、Hub 票据、配置签名复用。禁止默认自动执行未验证二进制；升级需维护者授权、本机策略允许、版本检查与失败恢复；回退不低于明确安全版本下限。

服务账户与文件按用途隔离；Agent 默认非特权（当前 root 模式需兼容迁移，不能宣称已实现降权），helper 仅保留所需能力，Unix socket + SO_PEERCRED + 独立票据验证不变。安装器不得把执行用户加入无约束 sudo 或 Docker 特权组。安装/卸载明确展示变更；默认保留已建立的 Fabric 网络与密钥，清除身份/网络须独立确认。日志不得输出凭证、TLS 私钥、WG 私钥、PSK 或敏感配置正文。

## 09 / 阶段实施与验收（P10.1–P10.6）

| 阶段 | 交付范围与强制验收 |
|---|---|
| P10.1（前置） | 修复 CI、双 Agent 真握手、三节点星型转发、ACL、撤权、超时回滚、helper 崩溃恢复。关闭现有高风险错误忽略问题，保留独立带外通道。 |
| P10.2 · PKI | 离线根/在线签发器、节点证书模型、证书链/用途校验、密钥文件权限、备份恢复、CA 轮换设计。拒绝伪造 CSR 与越权 SAN；根密钥不在 Hub。 |
| P10.3 · Enrollment | 单次凭证、管理员审批意图、CSR 注册、原子兑换、响应丢失恢复、安装引导。并发仅一身份成功；过期/重复/跨节点凭证拒绝；无长期共享凭证。 |
| P10.4 · mTLS | 独立 listener、统一机器身份上下文、WSS/HTTP 接入、续期/冻结/撤销、旧 Token 迁移。伪造证书、错误 CA、错 UUID、过期与已撤销连接均拒绝；关闭既有会话。 |
| P10.5 · Provisioning | 签名期望配置、版本 CAS、状态确认、原子落盘、能力交集、配置公钥轮换。跨节点、重放、过期及权限扩大拒绝；断线与重启恢复；Fabric 票据链保持独立。 |
| P10.6 · Delivery | 一键安装、签名 Release、服务隔离、重复安装、升级与回滚、文档。Debian 13 amd64/arm64 验收；无手填 Token/UUID/公钥，篡改包拒绝，升级失败可恢复。 |

P10.1–P10.6 为建议插入路线，P11 多核心/复杂拓扑与 P12 Gateway 保留。每阶段独立提交、DEVLOG 记录真实验证结果，测试失败不得标记验收完成。可以先做隔离设计/单测，但生产启用须满足对应前置关口；不要求将旧系统立即整体重写。

### 9.1 交付次序

首先固定基线提交和 CI；接着建立 PKI 与注册服务；随后并行验证 Agent transport 与身份生命周期；最后接入签名配置和安装器，进行旧节点迁移。每阶段提供配置样例、迁移和故障恢复说明，默认能力关闭。禁止用关闭证书验证、全局 root 权限、跳过票据或放宽 ACL 换取测试通过。

## 10 / 威胁模型与实机验收

| 威胁 | 控制与剩余风险 |
|---|---|
| 中间人 / 恶意边缘入口 | 可信 HTTPS 引导、CA/服务端名称验证、mTLS Hub 终止；初始信任包被替换仍是关键风险。 |
| 注册凭证泄漏与抢注 | 单次短期高熵凭证、摘要存储、事务消费、指纹审批；失窃者在合法节点前可能抢注。 |
| 节点证书私钥泄漏 | 独立短期证书、撤销序列号、关闭连接、重新注册；无法保护已被本机 root 控制的节点。 |
| Hub 数据库泄漏 | 不存节点私钥或凭证明文；在线签发/票据私钥分开。拓扑、身份元数据仍敏感。 |
| Hub / Issuing CA 失陷 | 本地策略、独立 helper、最小签发权限、离线根与带外撤权；不能完全阻止合法签名的恶意操作。 |
| 重放 / 旧协议绕过 | 单次凭证、证书状态检查、票据 nonce/epoch、配置 revision、mtls_only 标记。 |
| 错误配置 / 控制面离线 | 原子应用、last-known-good、失败状态、现有 Fabric 本地回滚；离线不能实时撤权。 |
| 发布链失陷 | 独立发布签名、版本下限、可审计构建；签名密钥失陷需带外替换信任。 |

### 10.1 最低测试矩阵

- 单元/集成：正常注册、错误 CA、伪造 CSR、并发兑换、响应丢失、签发事务失败、错误 UUID、重复序列号、续期、吊销、证书到期、时钟偏差、签名配置篡改/重放、跨节点访问、日志脱敏。
- 双/三节点 Debian 13：首次安装、mTLS WS 与 HTTP pull、现有监控/终端/文件/Docker/Fabric 回归；证书轮换不中断已建立 WG 数据平面；撤销控制面与 Fabric 撤权分别测试。
- 故障演练：Hub 重启、CA 轮换、签发数据库/密钥恢复、断网至证书过期、安装中断、升级失败、配置落盘失败、旧 Token 请求敏感接口。备份恢复后撤销状态不得丢失。
- CI：`make test`、`make vet`、`make fmt-check`、`make protocol-check`、`make vuln`、`make check-public`，增加 Linux 两架构构建与身份集成测试。真实证书/Token 不进入测试仓库。

上线验收须附环境、提交 SHA、二进制版本、测试记录、日志脱敏结果及失败项；只读/单节点测试不等于多节点生产验收。安全测试使用隔离网络和测试凭据，不接管现有生产节点。

## 11 / 开发者交接与未决事项

### 11.1 文档归档

建议 `docs/IDENTITY-ROADMAP.md` 为本规划唯一正文；PDF 为同版归档快照。实际实现后逐步新增 `docs/ENROLLMENT.md`、`docs/PKI.md`、`docs/PROVISIONING.md`，更新 `ARCHITECTURE.md`、`AGENT-POLICY.md`、`ACCESS.md`、`OPERATIONS.md`、`ROADMAP.md` 与 `DEVLOG.md`。不要把提案当作已实现功能，也不要在 README 宣称未验收能力。遵循 `AGENTS.md` 及公开仓库卫生规则。

### 11.2 待维护者决定

| 事项 | 建议默认选择 |
|---|---|
| CA 部署与引导信任 | 离线 Root + 在线 Issuing；公开可信服务器证书或带外固定私有 CA |
| 注册模式 | 单次凭证；高敏节点增加人工指纹确认 |
| 证书时长 | 72 小时；长期离线需求确认后调整 |
| 配置签名 | 独立 Ed25519 签名密钥、独立签名域，不复用票据密钥 |
| 旧节点迁移 | UUID 保留；显式迁移凭证；成功后永久关闭该节点 Token |
| PSK / 通用 Secret | 非首版必需；后续独立设计密钥封装与轮换 |
| 部署域名及端口 | 示例域名均为占位；实际 listener、证书与反代由维护者确认 |

### 11.3 基线与参考

- [PierOps 源码基线 6ff777e](https://github.com/realLeoKnox/pierops/commit/6ff777ec6ebe875a3e75ca2af1481ae1425b573a)
- [现有 ROADMAP](https://github.com/realLeoKnox/pierops/blob/main/docs/ROADMAP.md) · [AGENT-POLICY](https://github.com/realLeoKnox/pierops/blob/main/docs/AGENT-POLICY.md) · [FABRIC-ROADMAP](https://github.com/realLeoKnox/pierops/blob/main/docs/FABRIC-ROADMAP.md)
- 设计参考：[RFC 8446 TLS 1.3](https://www.rfc-editor.org/rfc/rfc8446)、[RFC 5280 PKIX](https://www.rfc-editor.org/rfc/rfc5280)、[RFC 7030 EST](https://www.rfc-editor.org/rfc/rfc7030)、[Go crypto/tls](https://pkg.go.dev/crypto/tls)。仅作协议设计参考，不宣称实现这些标准的全部功能。

**交付边界**：本文件为设计与验收建议；新增命令、API、目录、参数及阶段编号均尚待实现评审。本次不改仓库、不生成真实 CA 或凭证、不执行生产安装、不宣称已进行代码或实机验收。

## 2026-12-01 · P10.5-F 当前实现更新

在原 P10.2–P10.4 身份基础上，配置域新增独立离线信任更新、跨键精确历史、固定分支分页恢复、人工向前复核和 owner 预演发布；配置 generation/revision 与 PKI generation/serial 保持不同语义。配置更新不注册新 UUID、不替换证书或签发根，不降低现有 WithIdentity/WithConfigurationNode 的登记/续期/撤销/冻结 gate。

当前代码、隔离测试、真实部署三种状态分别在 [F正式交接](HANDOFF-P10.5-F.md) 列出。旧真实环境续期尚无后续仓库证据，不能从临时 PKI CI 推断生产续期。下一步仅为负责人及独立审查；P10.6-B、Executor EX0–EX6、AppAPI/MCP、P11/P12 未获本轮执行准入。
