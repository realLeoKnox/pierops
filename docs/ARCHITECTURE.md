# PierOps 最小架构

## 核心安全原则：纵深独立校验（Upstream Authorization Is Necessary, Not Sufficient）

**上游授权只是必要条件，而不是充分条件。** 人类审批、Hub 操作票据、有效证书和签名配置，均不能单独覆盖下游本地信任边界。每一层执行实体必须独立验证其负责的身份、用途、资源、状态、时效和本地权限；缺少必要证据或无法验证时默认拒绝。

权限沿调用链只能收窄，不能因下游判断而扩大；风险判定及审批要求只能增加、不能降低。上游风险与下游独立风险取较严格者，无法比较的约束取并集；必要时重新规划与审批。签名只证明被签内容及其授权来源，不证明代码、参数或操作后果本身安全。AI 自报的身份、风险、输入摘要或测试结果不构成独立证明。

| 子系统 | 上游信号不是充分条件 | 独立边界 |
|---|---|---|
| Operations | 有效票据不等于任意执行权 | 本地能力开关、非 root 执行身份、文件接口固定根；os.Root 不等同进程沙箱 |
| Fabric | 已授权网络计划不等于任意修改内核 | Net-helper 独立验票、SO_PEERCRED、资源所有权、专用接口/路由表与 ACL |
| Identity | 密码学证书链有效不等于业务身份有效 | 正向登记、完整证书绑定、有效期、撤销账本及认证 fence；全状态同时回退不在本地防护承诺内 |
| Delivery | 签名期望配置不等于扩大节点权限 | 请求能力 ∩ 本地策略 ∩ 环境支持；配置、票据、CA 与发布签名用途分离；按实际交付阶段启用 |
| Executor（规划） | Step-up 审批不等于通用 root 特权 | 可信 Runner 固定构建输入与产物；目标验证获批 Manifest、实际字节、状态和本地结构化动作；不要求目标重新构建源码 |
| MCP（规划） | Hub 颁发宽 Scope 凭证不等于模型可调用所有工具 | 适配器本地默认拒绝，在 tools/call 强制工具、参数、节点和任务策略；版本/摘要绑定租约与审计 |

以上原则适用于 HTTP、WebSocket、RPC、后台任务、恢复、迁移、传输及特权助手，不只适用于公开 API 的正常调用路径。证书撤销、会话吊销、任务租约取消和 WireGuard Peer 撤权分别有独立边界；不得承诺已经执行的外部副作用可以自动收回。安全回归应覆盖过宽上游授权、旧快照、重放、跨节点调用、状态漂移、间接特权升级及默认拒绝，不能仅检查正常流程成功。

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

2026-11-28 P7–P10.1（PierOps Fabric）更新：新增只读发现（`agent/internal/wireguard`、`network.read`）、Hub 事务化 IPv4 IPAM 与星型拓扑规划编排（`hub/internal/fabric`、`hub/web/fabric`）以及节点本地独立最小特权网络守护进程 `pierops-net-helper`（`agent/cmd/net-helper`、`agent/internal/nethelper`）：通过 `SO_PEERCRED` + 独立 Ed25519 票据防重放校验管理专属 `pf0..pf99` 接口、策略路由表 `51800..51899`（`noprefixroute`）、核心按接口转发与按接口三链默认拒绝 `inet pierops_fabric_<iface>` nftables 表，要求 `pierops-fabric:<iface>` 显式所有权标记并在变更后重读内核态完成收敛核验。详见 [Fabric 文档](FABRIC.md)。

2026-11-28 P10.2（PierOps Identity PKI）更新：新增 `hub/internal/pki` 与独立离线 CA 管理工具 `hub/cmd/pierops-pki`（纯标准库 `crypto/ed25519` + `crypto/x509` + `crypto/tls`），建立离线 Root CA（10 年，`MaxPathLen=1`，私钥严禁入 Hub）与槽位化在线 Issuing CA（1 年，`MaxPathLen=0`，`0600` 私钥与重叠窗口信任束）两级证书体系，签发 72 小时短期 Agent `ClientAuth` 证书（`spiffe://<trust_domain>/node/<uuid>`），通过 SQLite 正向白名单登记与撤销表（`pki_node_identities`、`pki_node_certificates`、`pki_identity_audits`、`pki_revocation_watermarks`）及外部 `revocation-ledger.json` 保障事务一致性与防撤销回退。未配置 PKI 时保持安全关闭，不静默生成 Root CA，且与 Hub 服务端 TLS 证书、Ed25519 操作票据签名密钥及 WireGuard 密钥严格隔离。详见 [PKI 文档](PKI.md)。

2026-11-28 P10.3（PierOps Identity Enrollment）更新：新增 `hub/internal/enrollment`、`hub/web/enrollment`、自研管理界面 `/api/admin/enrollment/ui` 及独立 Agent 注册客户端 `agent/internal/enrollment` + `agent/cmd/enroll.go`（两模块严格独立）。管理员创建带 256-bit 一次性凭证的 Grant（数据库仅存 SHA-256 摘要）；Agent 通过已验证 HTTPS（禁用 `InsecureSkipVerify` 与 TOFU）本地生成 Ed25519 密钥（`0600`）与 CSR，在单事务中完成凭证消费与证书登记，并支持基于原 Grant + `request_id` + CSR 指纹 + 单次 Ed25519 挑战签名的丢失响应安全恢复。P10.4 mTLS 在线接入与旧 Token 迁移尚未启用。详见 [Enrollment 文档](ENROLLMENT.md)。


## 2026-11-29 P10.4 当前架构（Codex）

P10.3 收尾后以完整不可变 PKI Generation 和 Agent Identity Generation 为基线。普通管理 Listener 承载 owner Identity Center 与 HTTPS Enrollment；专用 TLS 1.3 Listener 只承载 Agent 机器路由，不经过插件。`hub/internal/machine` 联合验证 PKI、持久认证模式和独立 fence，从真实 TLS 连接构造不可伪造上下文。所有敏感派发/结果重新授权，并与本机模式、PKI 排他撤销同步；后台处理证书截止及撤销断连，清空待处理能力/队列/会话。

Agent `internal/mtlstransport` 是所有 Hub HTTP/WSS 的共享可信传输，禁止混入 Legacy 或绕过 ServerAuth。`internal/enrollment/rotation.go` 使用同一安全存储锁持久化新密钥/CSR/候选 Generation，新证书确认后单一活动指针切换；Hub 同事务签发登记及审计，并用独立旧序列号截止 fence 与 PKI 撤销账本防 SQLite 回滚延长权限。默认 72h，约半生续期，重叠最多 5 分钟。独立服务进程租约限制为单 Hub，未实现 HA。

模式 legacy → migration_pending → mtls_only；冻结和永久撤销拒绝，owner 解冻只能恢复有效的 mTLS 身份。既有迁移保持原 UUID 及所有关联；Legacy 敏感操作收缩，不能以证书过期自动回退。证书认证不替代 RBAC、Ed25519 票据、本地策略、Net-helper 或 Fabric 数据平面授权。详见 [MTLS.md](MTLS.md)；此前阶段的未来式说明保留为历史背景，不代表当前缺少 P10.4 实现。

## 2026-11-29 后续框架：配置与交付

新增两端 `protocol/v2/provisioning.go`（逐字同步）、Hub/Agent `internal/provisioning` 和 Agent `internal/delivery`。Hub 仅验证草稿目标与 revision 快照；Agent 仅预演能力交集。它们不注册路由、不创建表、不持有配置签名私钥、不写运行配置。`agent/cmd/plan_install.go` 注册无宿主变更的 `plan-install`，先明确 Linux 双架构安装步骤。

P10.5 后续按 Store/独立 Signer/mTLS Adapter/Verifier/Agent State Store/Applier/Status Reporter 接通；P10.6 后续按发布验签/预检/暂存/服务隔离/升级恢复接通。当前只存在文档所列的预演模块，未来目录不以空实现冒充完成。实现切片见 [PROVISIONING](PROVISIONING.md) 与 [DELIVERY](DELIVERY.md)。现有票据、机器身份、本地策略与 helper 安全边界继续独立。

2026-11-29 P10.5-B：双端新增独立配置签名契约，Hub 内存 Signer 与 Agent 固定公钥 Verifier 构成已验签预演。签名域与公钥标识独立，不自动加载票据/CA 密钥；结构规范字节和目标/revision/有效期均复核。尚无网络入口、数据库 CAS、持久接受状态或自动应用，签名成功仍不能替代下游本地约束。详见 [配置签名边界](PROVISIONING.md#p105-b--配置签名与已验签预演)。

2026-11-29 P10.5-C：`hub/internal/provisioning.Store` 提供显式 SQLite 迁移、内部 Publish/Current；签名配置历史、revision CAS 与 `models.OperationAudit` 写在同一事务，提交失败不返回签名结果。读取验证签名/摘要、当前 head 与关联审计。Store 未接 Hub 启动或任何路由；授权、mTLS 模式、密钥装载及外部回滚水位仍是独立接入关口，不能因数据库事务成功而绕过它们。

2026-11-30 P10.5-D：新增 `hub/web/provisioning` 的 owner 会话发布/读取与机器配置 GET；管理/机器 Router 通过明确注入构造器接 Store，默认路径传 nil 不激活。管理员目标经过 `WithConfigurationNode` 的登记证书、PKI 与模式 gate，拉取目标只能来自真实 mTLS `IdentityContext`，并在读存储时通过 WithIdentity 复核。未接 bootstrap 密钥装载、Agent 拉取循环或自动应用，不将接口适配测试当作线上交付。


## 2026-11-30 P10.5-E 候选接受边界

Agent `internal/provisioning.Receiver` 显式调用现有具体 mTLS Client 拉取固定配置路径；持久 revision 与签名 envelope 通过独立受限目录下单文件原子替换提交。重启复核签名/节点/钥绑定，不因过期丢水位，Current 按当前本地策略重新计算交集。候选接受不等于应用，不改运行时能力、票据或 Helper；默认启动没有 Receiver。严格连续版本下的离线补版、活动/ACK、独立回滚防护和信任装载仍待后续。


## 2026-11-30 P10.5-E2 补版边界

Hub mTLS `/api/agent/config/sync` 接收规范 revision Header，在真实身份/模式/撤销 gate 下读取最多 16 个后继及本地 anchor 对应版。Agent 逐份验签、核对连续性与已保存 anchor，历史过期版本只作证据；仅将当前有效末版按原存储流程提交。Status 只反映候选接受水位/摘要；无运行时应用或远端 ACK。全批失败不部分前移，超过范围直接拒绝；独立防回滚与跨密钥历史仍未实现。


## 2026-11-30 P10.5-E3 回执不等于应用

Agent 显式 ReportCandidate → 受跟踪 mTLS ACK → WithIdentity → Store.Acknowledge，将候选摘要、发布审计引用、实际证书来源及回执审计/单调水位同事务保存。owner 读取区分发布 revision 与最近报告 revision。声明不能证明磁盘状态或实际应用，不增加能力，不作为票据/策略替代。运行时 bootstrap、自动应用和独立外部防回滚仍未接通。


## 2026-11-30 P10.5-E5 密钥文件不自动成为信任

Hub LoadSigner 与 Agent LoadVerifier 只读取独立预置的受限目录文件，校验标准 Ed25519 格式及带外预期完整配置 KeyID；Hub 还核对票据/CA/发布用途清单。配置正文或 Enrollment 无权提供初始信任。装载器不能证明清单完整、外部指纹可靠或全量本地状态未回滚；这些仍是 runtime 接线前关口。普通构造器、启动及应用路径未改变。


## 2026-11-30 P10.5-E6 数据库不是唯一回滚边界

受保护 Store 把配置 head/版本/回执和对应审计的全历史摘要，与独立目录 fence 文件及 SQLite marker 绑定。发布与 ACK 在外层 SQLite 事务内执行；外部先落 pending，数据库提交后外部再确认，最后返回。所有配置读取同样经过比对。崩溃后只在数据库匹配 pending 时向前确认；数据库旧状态不能自动清 pending。实际独立备份、防 root/同权限主体协调回滚和规模性能不由文件路径或 SHA-256 自动保证。原 PKI 外部撤销账本不受改动，配置框架仍未接 bootstrap。


## 2026-11-30 P10.5-E7 显式离线管理与隔离接线

受保护部署清单只从本地受限文件读取，装载独立 signer/用途公钥并打开现有文件数据库；pierops-config 提供带实例确认的 init/recover 与逻辑只读 check。check 使用 mode=ro 和已有锁，只报告而不确认 pending；SQLite WAL 辅助文件行为单独说明。隔离用例将该工厂与既有 owner/OTP、真实机器 TLS、配置发布/ACK 和外部水位连接，不新增公开初始化入口或 Hub 启动开关。Root 私钥不作为输入，容器工具不含端口或 Dashboard。

### E8/E9 正式配置运行时边界

正式 Hub 生命周期只在显式本地清单下创建受保护服务，管理和机器 Router 共用同一 FencedStore，独立 FULL 连接池指向真实身份主库。Agent 已确认 mTLS 后才运行单个有界同步任务。九类明确本地运维能力从 Allows 投影，传输特征标记不能当作配置能力。

候选接受与活动监控状态分开持久化；显式活动模式同时要求 Agent 独立外部联合摘要水位。只允许两个监控间隔形成覆盖层，调度读取同一完整快照；能力预演不接执行权限。先持久化再可见，崩溃只向前恢复；过期/运行中保护失效回到明确本地监控基础参数。此策略不推广到未来权限/生产变更配置。配置目录与外部水位协调全量回退仍是本地主机信任范围以外的问题。

### E10 活动状态与新鲜度边界

候选 ACK 与活动报告是独立协议。配置域复用 config.active 不可变审计记录保存状态变化，纳入相同 Fence 摘要；相同状态不增长历史。最近心跳采用有界临时缓存，重启后未知；不拿旧审计记录推断新鲜状态。Agent 只降低相同 ACK/心跳的发送频率，所有实际请求仍经原认证/验签/完整水位校验，服务端限额不放宽。监控生效行为由真实程序测试观察，认证报告本身仍是节点自报。

## 2026-12-01 · P10.5-F 最终结构补充

正式可选配置路径在 E8–E10 上扩展，不引入 Redis/MQ/外部库/第二套 PKI/新守护进程。配置签发权与本地管理员的离线信任变更权分离；固定初始完整配置 KeyID 绑定原持久域，独立 generation 定义当前键角色，原 revision 跨键连续。Hub config.trust 审计中的精确历史摘要由已保护的 SQL/Fence 事务授权；Agent trust.json 与 accepted/active/recovery 元数据在原外部 Fence 中联合耐久。旧键退役/撤销后只作精确历史验证材料，不能活用或授权未知回溯签名。

机器恢复路由仅位于 mTLS 监听器，沿用 WithIdentity 的登记/冻结/撤销/续期并发 gate；管理员读取/预演/发布复用 WithConfigurationNode 和现有 owner/同源/step-up。短 Sync 与分段 recovery 分开，后者固定完整分支及末版；受保护进度先持久记账，完整原证据最终通过才接受候选。人工恢复不提供force-reset。

预演是至多128份/120秒的进程内不可变草稿引用，包含用户/节点、proposal、信任 generation/签发键与截止；重启丢弃并重新预演，不是通用审批引擎。发布仍在受保护事务内再次 CAS/签发瞬间期限核对，普通配置不能编辑信任/身份/本地策略。能力 mask 与基础参数为有限、可比较的遥测标量，既不是授权也不是远程证明。

Fence 性能优化只复用单次流式 SQL 扫描目标，保留原域/列/结构/顺序的 canonical JSON 摘要；旧编码器对照和字段覆盖测试约束兼容性。无跨请求摘要结果缓存，每次仍读取独立外部文件和完整 SQL 历史；root/same UID 同时恢复所有独立可信状态仍不在保证内。源码/测量/交接见 [配置文档](PROVISIONING.md)、[性能报告](PROVISIONING-PERFORMANCE-2026-12-01.md)、[F交接](HANDOFF-P10.5-F.md)。
