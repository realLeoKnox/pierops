# P10.5 · 期望配置框架

状态：2026-11-30，P10.5-E8 正式受保护接线与 E9 监控覆盖层分别通过 CI #62/#63。E10 增加独立活动报告、只读展示和性能测量，d812562 的 CI #65 四项已核实成功，正式进程249.13秒；详见阶段交接。默认关闭，只覆盖上报秒数与基础信息分钟数；能力始终仅预演，P10.5-F 换钥/长期离线恢复及真实生产验收尚未完成。现有 mTLS/RBAC/票据/Local Policy/Net-helper 边界不变。

## 模块边界

```text
hub/protocol/v2/provisioning.go     实验性配置草稿契约
agent/protocol/v2/provisioning.go   独立模块中的逐字副本，protocol-check 防漂移
hub/internal/provisioning/         Prepare：校验快照，输出 unsigned_draft
agent/internal/provisioning/       Plan：计算能力交集，输出 preview_only
```

P10.5-A 原始纯函数预演链如下；P10.5-B 的已验签预演链见下方补充：

```mermaid
flowchart LR
    Draft[配置草稿] --> Hub[Hub Prepare]
    Hub --> Unsigned[未签名草稿]
    Unsigned --> Agent[Agent Plan]
    Local[本地能力快照] --> Agent
    Support[环境支持快照] --> Agent
    Agent --> Preview[预演结果 / 禁止应用]
```

图中没有网络传输或运行时应用。`Prepare` 不证明操作者已通过 RBAC；`Plan` 不证明签名已验证。它们目前都没有生产调用方。

| 契约字段 | 当前规则 |
| --- | --- |
| schema_version | 实验版本 1，后续签名协议评审前不承诺外部兼容 |
| node_uuid | UUID 格式且与调用方提供的目标完全一致；未来必须来自已验证机器身份 |
| base_revision / revision | 必须匹配提供的当前快照并递增 1，拒绝溢出；不是持久 CAS 或防重放实现 |
| issued_at / expires_at | Unix 秒，拒绝未来签发、过期及无效窗口；只限定接收预演，未定义运行中 last-known-good 的失效动作 |
| monitoring | 上报 1–3600 秒、基础信息 1–1440 分钟，先作为草稿边界，不改变 Agent 当前参数 |
| requested_capabilities | 使用现有能力名称白名单；拒绝未知/重复名称，空集表示无运维能力意图 |

草稿解码限制 64 KiB，拒绝未知字段及多份串联 JSON。草稿解码本身不用于验签；正式签名载荷经过下述规范字节检查，拒绝歧义编码。

不允许草稿携带 Token、TLS/WireGuard 私钥、CA、服务端地址、本地目录白名单、执行用户、Docker/helper socket。网络意图继续交给现有 Fabric 编排和票据链，不在普通配置中直接下发内核写命令。

原始未签名预演有效能力为请求 ∩ 本地上限 ∩ 环境支持，同时返回被阻止的请求能力。Plan 结果固定 `signature_verified=false`、`apply_supported=false`，不替代 RBAC、单次操作票据或 helper 复核，不用于运行时能力公告。

## 后续实现顺序

| 步骤 | 归属与产物 | 接入前关口 |
| --- | --- | --- |
| P10.5-A（已实现） | 契约、Hub 草稿、Agent 能力预演 | 双端协议一致、目标/版本/时间/权限边界测试 |
| P10.5-B（已实现纯函数层） | Hub 独立配置签名器、Agent 固定信任验证器 | 独立密钥/签名域、规范字节、篡改/错钥/跨节点拒绝；不能复用票据或 CA 私钥 |
| P10.5-C（已实现内部存储） | Hub revision 存储、内部草稿发布与审计（管理员适配器待 D） | 数据库 CAS 与审计同事务；发布失败不可留下已可获取的孤立版本 |
| P10.5-D（Hub 适配器已实现，默认关闭） | mTLS 配置拉取与状态确认适配器 | 身份来自真实 mTLS，节点只读取自身配置；管理发布沿用 RBAC/二次验证/同源约束 |
| P10.5-E（候选接收首片已实现） | Agent 固定根状态存储、候选/活动指针、last-known-good | 持久防重放、原子落盘、重启恢复、本地策略复核；未知/越权意图不得扩大权限 |
| P10.5-F | 管理预演界面、确认结果及公钥轮换 | 签名信任更新、回滚用新 revision 表达、断线及失败恢复验收 |

未来层次为 `Hub Store → Config Signer → mTLS Adapter → Agent Verifier → State Store → Applier → Status Reporter`。只在对应步骤需要时新增模块与迁移，不先创建空表、返回伪成功的 API 或占位后台任务。配置公钥的初始可信固定及轮换必须独立设计，不能因 Enrollment 返回了某个公钥就自动信任它。

E1–E7 为下方分片实现记录，描述各片完成当时的状态；当前启用方式与活动语义以文末 E8–E10 为准。换钥及更长期离线恢复仍待实现。P10.4 实机尚未覆盖的生命周期测试仍保留在 [验收报告](ACCEPTANCE-2026-11-29.md)，不因框架推进而变为已完成。

## P10.5-B · 配置签名与已验签预演

新增双端 `protocol/v2/config_signature.go`、Hub `internal/provisioning.Signer`、Agent `internal/provisioning.Verifier`。它们不在 Hub/Agent 启动时初始化，也未产生真实配置密钥。

- Ed25519 使用独立域 `pierops-config-v1\x00`，签名正文为域 + 完整 KeyID + NUL + 规范载荷。KeyID 为 `config-ed25519-sha256:` + 公钥完整 SHA-256，不复用短票据指纹。版本当前只允许 1，不做降级兼容。
- SignedConfig 固定顺序为 version、key_id、payload、signature；payload 是规范草稿 JSON 的无填充 base64url，signature 为同编码的 64 字节签名。草稿字段以 Go 固定结构顺序输出、整数用十进制，能力排序且空集输出 []。这不是通用 JSON canonicalization 标准。调用方用 json.Marshal 生成完整 envelope，接收端要求逐字一致，不允许 pretty print 或末尾换行。
- 接收 envelope 上限 128 KiB、解码载荷上限 64 KiB。签名验证后再解码载荷，并按固定结构重新编码比较实际字节；重复/未知/遗漏字段、null、替代编码、未排序能力、空白或尾随数据都被拒绝。验签前不会信任其中的 UUID 或 revision。
- Hub 构造器复制独立私钥，检查 seed/public 一致性，可传入现有票据/CA/发布公钥作禁止复用列表；无法仅凭一把裸密钥证明其从未被其他子系统使用。正式装载器必须收集这些公钥并执行独立用途检查，不得传空列表后宣称已保障部署密钥隔离。Signer 仍对目标、revision 和有效期复核，签名成功不是事务发布。
- Agent 构造器复制带外提供的固定配置公钥，不从 envelope 接收新公钥，不将票据公钥/Enrollment 返回值自动当作配置根。可信固定/轮换流程尚未实现，启动配置也没有新增自动信任开关。
- VerifyAndPlan 成功才返回 `signature_verified=true`、`mode=verified_preview_only`，仍为 `apply_supported=false`；能力继续受本机及环境交集限制。原始 Plan 继续明确未验签。此验证器基于调用方 revision 快照，单独使用时无持久防重放或崩溃恢复保证；Hub 内部事务存储见下一节，Agent 持久接受状态仍待 E。

当前闭环：`Prepare → Signer.Sign → JSON → Verifier.VerifyAndPlan → verified preview`。该闭环由隔离测试验证，未通过真实 mTLS 传输，也未上线服务器。配置签名不代替 RBAC、本地策略、短期单次票据或独立 Helper。

## P10.5-C · 内部事务版本存储

新增 `hub/internal/provisioning/store.go`，沿用 SQLite/GORM。`NewStore` 仅创建服务对象，`Migrate` 显式创建 `provisioning_config_heads`、`provisioning_config_revisions` 并确保现有 `operation_audits` 模型可用；没有注册到 Hub 启动或运行现有数据库迁移。测试仅使用临时数据库。

| 操作 | 当前行为与边界 |
| --- | --- |
| Publish | 接收已获上游授权的内部调用、目标 UUID、真实 Actor、请求号和完整草稿；不是公开管理员 API，也不自行完成 RBAC/二次验证 |
| 并发发布 | SQLite 写锁在读取 head 前获取，更新 head 时执行 revision CAS；复合主键约束节点/版本，唯一索引约束节点/请求号。不依赖进程内互斥锁 |
| 原子提交 | 签名与版本记录、config.publish 审计、head 更新在同一事务；最终 COMMIT 成功后才返回 SignedConfig。审计或写入失败返回空 Publication，回滚全部写入 |
| 相同请求重试 | 同节点、请求号、Actor、规范草稿摘要完全一致，返回原记录且不追加审计；正文或 Actor 不同则 ErrRequestConflict。草稿仍须在当前有效期内；新请求基于旧版本则 ErrConfigRevision |
| Current | 同一读事务中获取 head 和对应签名版本，检查摘要、完整签名、UUID/revision、原签发时间绑定及关联审计；再按当前时间检查有效期。过期/损坏拒绝，不返回旧配置代替 |
| 结构完整性 | head 必须等于该节点历史最大版本；缺失、回退 head 或孤立记录拒绝。未发布节点返回 ErrNoConfiguration；Publish 不会为不存在的 Client 创建设定 |

版本范围限定 SQLite 有符号 64 位正整数；0 为尚未发布。草稿有效期会在取得事务写锁后再次检查，等待锁至过期不能发布。SQLite 超出锁等待期限、磁盘错误或上下文取消直接返回错误；调用方只能使用同一请求号和同一正文有界重试，不能悄悄换请求重新签发。

数据库保存可公开给授权目标的签名配置和摘要，不保存配置私钥。审计复用现有检索表，只记录 Actor、节点、revision、请求号和完整 envelope 摘要，不含配置正文、凭证或原始错误。请求号须使用服务端安全标识，不应用秘密充当请求号。版本历史当前无编辑/删除/GC 接口。

### 正式接入前必须保留的关口

- Publish 是内部存储边界，不能把任意客户端传来的 Actor 或 node 直接转交它。P10.5-D 管理端需从服务器认证上下文解析真实 Actor，独立复核 owner/二次验证/同源/请求限额；机器端 node 只能来自已验证 mTLS，不能自报。当前只检查 Client 存在，不宣称已核实机器 mtls_only 或授权模式。
- 当前 Store 只使用一个固定配置签名公钥检查历史，尚不支持换钥后历史信任集合；切换到未知签名键会拒绝现有记录，不自动重签历史。配置密钥文件装载、信任固定和轮换单独实现。
- 数据库内 head/历史/审计相互检查可以发现局部破坏，**不能检测整份 SQLite 与所有历史一起恢复到自洽旧版本**。Agent 持久接受水位与 Hub 独立外部状态仍是后续防回滚关口，不得把本阶段数据库 CAS 称为灾难恢复防重放。
- 没有 Agent ACK、候选/活动指针、实际配置应用或撤销配置流；发布成功只代表 Hub 内部记录事务已提交，不代表节点收到、同意或应用。

实测覆盖独立连接并发 CAS、相同请求并发幂等、重开数据库、审计/版本/head 写入及延迟外键 COMMIT 失败、取消/超时有效期、缺失节点、过期后新版本、签名/摘要/审计及 head 回退破坏。现有票据、RBAC、本地策略和 helper 边界不变。

## P10.5-D · Hub 管理发布与 mTLS 拉取适配器

新增 `hub/web/provisioning.Handler`，通过管理路由 `RegisterWithProvisioning` 与机器路由 `NewRouterWithProvisioning` 显式注入 Store/机器身份服务。普通 `Register` / `NewRouter` 仍传 nil：对应配置路径返回服务不可用，**没有默认密钥、自动迁移或环境变量启用入口**。本轮测试在临时 Hub 数据库与测试 CA 上注入服务，未部署服务器。

| 路径 | 边界与返回 |
| --- | --- |
| POST /api/admin/config/nodes/:uuid/publish | owner 用户会话、现有敏感操作二次验证、JSON 同源规则；body 为 confirm_uuid 与 proposal，要求路径/确认值/草稿 UUID 完全一致；Idempotency-Key 必填（8–64 字节安全标识） |
| GET /api/admin/config/nodes/:uuid/current | owner 用户会话；返回已发布记录及审计引用，拒绝 query 选择器 |
| GET /api/agent/config | 只在独立机器 Router 注册；需要真实受跟踪 TLS 连接、登记证书和 mtls_only，目标 UUID 只从验证上下文读取；返回可直接验签的规范 SignedConfig 原字节，无 envelope 包装或尾随换行 |

管理员接口沿用 Identity Center 的 owner/敏感校验，但本阶段显式要求用户会话，不支持 API Key 代替人类发布。Actor 来自服务器认证上下文；JSON 中 actor 等未知字段拒绝。建议 OTP 使用 `X-2FA-Code` Header，body 不接收 OTP 字段。Publish 内部的 request ID/revision 幂等规则继续有效；冲突 409，无配置 404，坏输入 400，授权拒绝 403；存储/签名状态不可用返回 503，错误不回显私密内容。

管理发布/读取通过 `machine.Service.WithConfigurationNode` 复核当前登记证书、PKI 链/状态、独立撤销账本及机器模式/fence，持有现有 authorization/PKI 校验锁完成存储调用，不要求监控 WSS 在线。冻结或撤销不能由 owner 发布权限绕过。机器拉取还通过 `WithIdentity` 再校验请求关联的真实证书与同一机器服务，不以客户端 JSON、Header、principal 或伪造 TLS 字段建立身份。撤权提交后新操作拒绝；已进入有界读取的响应不承诺零毫秒收回。

请求限额：每 Handler 最多 8 个进行中操作，来源桶最多 1024 个，来源 burst 20/每秒补 1、全局 burst 100/每秒补 20；饱和返回 429 或 503。发布正文 16 KiB，HTTP 外层 ingress 在身份/OTP 读取前设置读取期限，业务数据库调用最多 10 秒。拒绝重复字段（包括大小写别名）、未知字段、多份 JSON、过深嵌套、null 根对象、跨站写和超限输入。机器 GET 拒绝 query、Authorization、非空/流式正文；普通 Legacy 路由没有这个配置入口。响应均 no-store。

实际验证覆盖：完整管理 Router 的 Cookie/owner/OTP/Origin 边界、请求重试只生成一次发布审计、规范响应经实际 TLS 连接拉取和验签、另一节点无配置、待确认身份、冻结后的拉取及发布拒绝、伪造 Header/TLS 字段无法制造身份、默认路由禁用、限流/并发与 JSON 边界。TLS 配置测试作为现有生命周期测试的新子用例，避免同一进程重新初始化已关闭的全局数据库；原 TLS/撤销/续期断言保留。

### 尚未激活的部分

本轮完成的是 Hub HTTP 适配层：Agent 尚无自动配置拉取/确认或持久接受状态，未新增“已应用”回报。正式配置签名密钥安全装载、公钥可信固定/轮换、独立回滚水位与 Agent 原子状态均须完成后再接 Hub bootstrap；不能只调用注入函数就宣称可生产启用。P10.5-E 先做 Agent 拉取、已验签候选与持久 revision，再决定最小监控参数应用。P10.4 未覆盖的实机验收继续保留。


## P10.5-E · Agent 候选接收与持久水位（首个切片）

`agent/internal/provisioning.Receiver` 是显式调用的接收库，没有接入 Agent 启动、命令或后台轮询。`InitializeReceiver` 仅用于带外准备好的独立空目录；`OpenReceiver` 用于重启，缺失、损坏或不安全状态直接失败，不隐式重新初始化。配置公钥继续由独立可信调用方提供，不能从 Hub 返回值自动导入。持久文件绑定节点 UUID、完整配置 KeyID、revision、接受时间及完整规范签名 envelope。

- `Pull` 只接受现有具体 `mtlstransport.Client`，检查其证书元数据节点，固定 GET `/api/agent/config`；复用同源、TLS 1.3、独立 ServerAuth CA、客户端证书和禁止重定向机制，无普通 HTTP client、Legacy token 或客户端路径选择入口。总超时 15 秒，响应上限 128 KiB，读完整正文后检查时间与取消状态，非 200 不落盘。
- `Accept` 在同一进程互斥与跨进程目录锁内，使用持久 revision 验签并检查严格连续的 `base+1`，重算请求 ∩ 本地 ∩ 环境支持。旧版本、重复 envelope、跳版、错误节点/密钥、过期及钟表回退拒绝；拒绝不提升水位。返回 `accepted_candidate_only`，`signature_verified=true`、`apply_supported=false`。此状态不是“已应用”。
- 独立目录必须预先存在，权限 0700；文件 0600。参照 Enrollment 的路径校验和存储模式，拒绝不可信 owner、可被其他用户写入的非 sticky 祖先、用户符号链接以及非普通文件；通过 `os.Root` 固定目录句柄，Unix flock 限制单个接收者。非 Unix 安全失败，不退化为无锁写入；没有重构身份存储。
- envelope 与水位保存在单一 `accepted.json`，随机独占临时文件写入、文件 fsync、原子 rename、目录 fsync 后才返回成功。任意写错误关闭当前接收者，必须重开决定磁盘上的完整旧/新状态；不能继续使用不确定的内存水位。初始化和运行时状态文件不混入 Enrollment 或其他工作目录。
- 重启以原接受时间重新验证签名及版本绑定，即使候选随后过期仍保留水位；`Current` 使用当前时间及新的本地/环境快照重算预演，过期拒绝使用，但可接收基于原水位的新有效后继。尚无活动指针、last-known-good 应用回退、运行时权限公告或 ACK。

### 启用前仍需解决

这是持久候选接受框架，不是完整 P10.5-E 或可上线配置控制。Hub 目前仅返回当前版本，离线 Agent 若错过中间 revision 会安全拒绝跳版；后续须提供有界、授权的历史补版或明确的签名重同步协议，不允许靠清空状态解决。重复当前版本现在作为重放拒绝，自动轮询/幂等状态确认也尚未实现。

本地文件保护不能检测同一权限主体/管理员将完整状态恢复为自洽旧快照，也不能防御管理员删除整个目录并显式重新初始化；独立回滚水位、部署身份与可信初始公钥/轮换仍是正式启用前关口。候选失效时不擅自改变现有监控参数或执行权限。密钥安全装载、Agent 活动应用/ACK、管理界面、密钥轮换及 P10.4 剩余实机验收仍未完成；本轮未接触 VPS 或真实 CA。

隔离验证包括真实双向 TLS 拉取、HTTP 错误/重定向/超限/取消、并发只接受一次、重开拒绝重放、过期后继、策略收紧、状态/节点/钥绑定破坏、权限与符号链接拒绝、rename 前后故障恢复。故障钩子模拟提交边界错误，不能替代断电文件系统或生产机验收。


## P10.5-E2 · 有界离线补版与本地候选状态

新增双端 `protocol/v2/config_sync`、Hub `Store.Sync`/机器接口以及 Agent `Receiver.PullSync`/`AcceptSync`/`Status`。原始单份 `Pull`/`Accept` 仍保持严格逐版行为；本节增加单独的完整恢复流程，替代上一切片“latest-only 导致漏版无法恢复”的当前限制，但不承诺无限历史恢复。

| 环节 | 规则 |
| --- | --- |
| GET /api/agent/config/sync | 仅机器 Router、实际受跟踪 mTLS 与 WithIdentity 撤销/模式复核；目标只取证书身份。唯一选择参数是单个 `X-PierOps-Config-Revision` Header，必须为规范十进制 uint64；无 query/正文/Legacy Authorization |
| 范围 | 一次最多 16 个后继，另带已接受版 anchor（非零水位时）；拒绝负数、别名、重复 Header、倒退及超限，不返回不完整成功页 |
| Hub 快照 | 同一 SQLite 读事务内检查 head/最大历史、逐版签名/摘要/发布审计及缺版；返回 current head 必须当前有效。历史条目在原签发时间验证，过期中间条目只作证据 |
| Agent 校验 | 总正文上限 `17*128KiB+4096`，15 秒请求；规范 JSON、最多 17 个 envelope，解码中先限制条目数。节点/base/head/count 必须一致，所有签名连续递增；未来签发拒绝，末版按当前时间验签与时间校验 |
| 本地 anchor | 非零水位要求首份 envelope 与本地已保存原字节完全一致。仅拥有一份同 revision 的另一合法签名也不能改写已接受历史；缺失/不一致一律拒绝 |
| 提交 | 中间条目绝不应用或单独提交水位；全批验证及末版本地策略预演成功后，沿既有单文件原子提交仅保存末版。坏尾部、缺版、取消或不确定提交不返回成功 |
| 相同 head 重试 | 仍核验 anchor、所有签名与末版有效期，重新计算当前本地/环境交集；无需落盘，不把重复拉取等同一次新接受 |
| Status | 返回 `no_candidate` 或 `accepted_candidate_only`、持久 revision 和完整 envelope SHA-256；无正文/凭据/能力扩大，不代表该候选仍有效，更不代表已应用 |

恢复后的磁盘格式没有改变，重开仍验证最终已接受 envelope 和接受时刻。进程间锁、权限/owner、原子提交与错误后关闭边界不变。两次并发恢复若期间水位改变，旧 base 批次拒绝，调用方需重新获取水位，不自动覆盖。Status 是本地状态快照，**远端 ACK 的持久化、认证、审计与管理端展示尚未实现**。

补版 wrapper 本身不是独立签名的“全球最新”证明；安全依赖各份固定钥签名、节点/版本连续性、本地 anchor 及可信 mTLS Hub 的快照。完整 Hub/Agent 状态一起恢复的自洽旧快照、超过 16 个后继的恢复、换钥跨历史、可信公钥初始装载与独立外部水位仍待设计。不能通过删除本地状态或放宽验签绕过上限。模块仍需显式注入，Hub/Agent 正常启动均未激活，不生成密钥或修改 VPS。

测试覆盖过期历史与有效末版、从零或非零水位恢复、同 head 幂等、策略收紧、篡改/缺版/乱序/未来签发/过期末版/边界超限、已签名 anchor 分叉拒绝、坏尾部不部分提交及不确定提交重启恢复；真实 TLS 验证 Hub 机器接口的身份隔离/冻结/pending/输入边界与 Agent 的固定路径/水位 Header 拉取及重试。


## P10.5-E3 · 候选 ACK、事务审计与管理读取

新增双端 `ConfigAck`/`ConfigReceipt` 契约、Hub 内部 Acknowledge/Receipt 和机器 ACK、owner 读取适配器，Agent 提供显式 `ReportCandidate`。它们仍不接 bootstrap/轮询，不生成签名密钥，也不应用候选。

- ACK 正文只有 version、固定 mode=`accepted_candidate_only`、revision 与完整 envelope SHA-256；规范 JSON 不接受重复/未知字段、Node UUID、时间、权限或 applied 声明。上限 4096 字节；机器 ingress 在身份/正文解析前限制实际 socket 读取期限和大小。
- `POST /api/agent/config/ack` 只在机器 Router；从受跟踪 TLS 上下文获取 node、当前证书序列号及完整指纹，再在 WithIdentity 的撤销/模式 gate 下调用存储。不信任 Header、自报 UUID 或普通 principal。拒绝 query、Legacy Authorization 和非标准 application/json 正文。
- Acknowledge 先取得 SQLite 写锁，再验证 head/历史完整性、目标发布签名/摘要及发布审计。回执、`config.ack` 操作审计和独立 receipt_revision 水位 CAS 同一事务提交，COMMIT 成功后才返回回执；中途或延迟外键提交失败全部回滚。仅显式 Migrate 新增 receipts 表和 head 字段。
- 回执水位单调递增；相同 revision/摘要返回原回执、不重复审计。较旧报告、未来版本或摘要冲突拒绝。原证书归属保留在服务端记录/审计中，续期后的同节点可重试，但所有请求仍需当前有效身份。最新回执删除、指针回退或关联审计破坏会报错，不自动退回旧回执。
- Agent ReportCandidate 从持久 Status 取快照，只走已有具体 mTLS Client 的固定路径；请求 15 秒，回执 4096 字节上限。仅在 node/mode/revision/digest、服务端时间和审计 ID 匹配后返回成功。丢响应或报错不改变本地接受水位，重试由服务器幂等处理；并发推进后的旧快照仅表示旧候选报告，不会倒退本地配置。
- `GET /api/admin/config/nodes/:uuid/receipt` 要求 owner 用户会话及当前目标身份/撤销 gate，拒绝 query。返回 published_revision 与 receipt（未收到时 null），方便明确区分“已发布/未报告/报告旧版/报告当前版”。不支持 API Key 或非 owner，默认未注入时 503。

**回执只证明已认证节点提交过该声明，不能证明节点磁盘真正持久化、正在使用该配置或遵守本地策略。** 节点被攻陷后可谎报；配置摘要匹配与证书身份核验不能充当远程证明、能力授权或应用完成。过期候选可报告历史接受状态、owner 可读取历史回执，但不能据此应用过期配置。收到回执也不替代 RBAC、短期票据、本地策略或 Helper。

本轮实测覆盖独立连接并发幂等、发布与回执版本分离、过期后读取/重试、重开数据库、摘要/节点/版本/模式/证书格式拒绝、审计及回执/水位写入与 COMMIT 失败、取消和局部回退破坏；真实双向 TLS 下的 ACK/重试、另一节点、pending/冻结拒绝及 owner 读取。Agent 对重定向、错误/超限/错摘要/错节点/应用声明回执全部拒绝且不改变本地状态。

下一步为只读管理状态展示；实际应用、后台拉取/报告调度、密钥可信装载/轮换、独立外部水位、长期离线恢复仍待完成。完整 SQLite 与全部回执/审计一起回滚无法由当前内库关系检查检测，仍需独立防回滚关口。


## P10.5-E4 · 身份中心只读候选回执

Identity Center 为选定节点新增“配置候选回执”面板，只有主动点击才请求 owner receipt 接口，不为列表中全部节点自动查询，不发布、应用或报告配置。展示已发布版本、节点报告版本、完整摘要、Hub 首次记录时间及两类审计编号；明确区分尚无报告、报告旧版和报告当前候选，全部不等于实际应用或当前有效。

读取失败/503/404/会话或节点身份拒绝时清空旧内容；切换节点、刷新或离页会取消正在读取的候选状态。响应还须与当前节点/mode 匹配，版本与审计编号须为 JS 安全整数、摘要为完整小写 SHA-256。过大版本拒绝显示，避免精度丢失产生错误一致判断。晚到的上一节点响应不能覆盖当前节点。正文全部通过 textContent 写入，不添加新写接口或认证旁路。

`make ui-check` 使用无额外依赖的 Node DOM 场景测试，覆盖只读/主动加载、无报告/旧报告、错误后清空、错误节点/applied/不安全数字拒绝和异步串节点防护，并纳入 CI。桌面与 390px 移动视口用真实 Chrome + 隔离模拟 HTTP 数据渲染检查，长摘要换行、表格保留内层滚动，页面无横向溢出；不作为真实登录、线上服务或生产验收。

本面板仍会在未显式启用服务的普通 Hub 显示服务不可用；不会因有页面而初始化配置密钥、表或 Agent 循环。后续主要关口为独立配置密钥/公钥的可信装载、外部回滚水位和活动配置应用，再按路线推进安装交付。


## P10.5-E5 · 配置签名密钥与公钥的显式安全装载

新增双端逐字相同的 `internal/configkey` 文件读取模块，由一致性检查防漂移；Hub `LoadSigner`、Agent `LoadVerifier` 为显式装载 API。没有增加启动参数、环境开关、迁移、密钥生成或网络信任入口，正常运行仍不启用配置服务。这一步完成装载边界，不代表初始公钥分发、轮换或部署信任已经完成。

| 装载项 | 当前要求 |
| --- | --- |
| Hub 配置私钥 | 一个标准、无加密、无 PEM Headers 的 Ed25519 PKCS#8 `PRIVATE KEY`；文件 0400/0600；预期完整配置 KeyID 必填且匹配 |
| Agent 配置公钥 | 一个 Ed25519 PKIX `PUBLIC KEY`；文件不可执行、不可被组/其他用户写入，允许公钥只读共享；带外预期完整 KeyID 必填且匹配 |
| 目录 | 必须预先存在，owner 为当前用户或 root，最终目录仅 owner 可访问；祖先不允许不可信 owner 或非 sticky 的组/其他可写路径。拒绝用户符号链接，只允许 root 所有的 macOS 系统 `/tmp`、`/var` 别名 |
| 文件读取 | 单一文件名、4096 字节上限、普通文件、owner 检查及单硬链接；`os.Root` 固定目录、NOFOLLOW/NONBLOCK 打开，打开前后 inode 一致且复核权限；不创建锁、文件或目录，非 Unix 安全失败 |
| 格式 | 要求 PEM/DER 规范重编码一致，拒绝前后杂字、多块、证书/错算法、加密或非规范编码；错误不回显文件路径、正文或底层解析细节 |
| 用途隔离 | Hub `KeySeparation` 必须提供有效票据公钥、至少一个 CA 公钥，以及所有已存在发布公钥；任何已知 key 与配置 signer 相同均拒绝。没有发布密钥时允许 Releases 为空 |

预期 KeyID 必须来自独立可信的运维输入/后续受保护部署配置，不能由待装载文件自己计算后当作预期值，也不能从 Enrollment、Hub 配置响应或相邻的未受保护文件取得。装载器无法证明调用方提供的用途清单完整；正式 bootstrap 还必须收集离线 Root 公钥、所有在线/历史 Issuer、票据与已存在发布信任键，再调用装载 API。当前没有这样的生产接线，不能传一份不完整清单便宣称完成部署密钥隔离。

成功装载的 signer/verifier 使用内存快照，文件替换不会自动切换信任；新文件若不匹配原预期 KeyID 会失败。内存签名器复制完成后清理临时私钥切片仅是尽力处理，不承诺 Go 运行时内存零残留。根目录权限、预期 ID 与清单均依赖受保护的本地部署状态；同权限主体/root 失陷或整份部署状态回滚仍不由此解决。

隔离测试验证标准装载后实际签名/验签、用途复用与缺失清单拒绝、错指纹/票据短 ID 拒绝、公钥替换不改现有 verifier、无副作用读取，以及权限/owner/可写祖先/路径穿越/符号与硬链接/FIFO/超限/错误算法/歧义格式拒绝。测试只生成临时测试密钥，不读取生产文件。下一切片为独立外部回滚水位和崩溃一致性设计，再评估启用或活动应用；轮换/长期离线恢复仍待实现。


## P10.5-E6 · 独立外部水位与只向前恢复

新增显式 `InitializeFencedStore` / `OpenFencedStore`，仍返回现有 Store，因此可由原适配器注入，无新增外部 API。没有接 Hub 启动、环境开关或正式数据库。原 NewStore 保留隔离测试用途；数据库一旦存在 fence marker，旧 Store 对象的发布、读取、补版、ACK、回执和 Migrate 均拒绝绕过，检查放在原事务中，写操作先取得 SQLite 写锁。

### 保护对象与信任条件

- 独立目录中的 `fence.json` 绑定受保护部署 InstanceID、配置签名 KeyID、已确认 sequence/digest 及可选 pending；不含配置正文、私钥或凭据。预置目录 owner-only、文件 0600、受限 owner/路径/普通文件/单硬链接、os.Root、NOFOLLOW/NONBLOCK、Unix flock；4 KiB 上限、规范 JSON。原子替换包含文件与目录 fsync。
- SQLite 的独立 marker 与外部水位比对，摘要覆盖全部配置 head/版本/回执及 config.publish/config.ack 审计命名空间，逐表排序、流式 SHA-256，排除普通运维/PKI 的其他审计流量。仅把 sequence 留在最新而回退配置内容也会拒绝，不只比较一对数字。
- 仅支持文件型 SQLite、WAL 与每个实际事务连接的 synchronous FULL/EXTRA；不自动修改部署 PRAGMA。拒绝内存库、附加数据库和数据库目录内的水位目录。**目录不同不等于独立备份或防篡改**：运维仍必须把水位从数据库回滚/卷快照恢复集中分离；同权限主体/root 或协调回退数据库与水位仍无法由本机制检测。
- 第一次初始化只允许配置所属表、配置审计和外部目录为空，且必须已显式 Migrate。不会收编已有历史、从缺失水位自动初始化、降低水位或自动换 key。初始化中断后不自动重置；已有历史迁移与人工信任重建工具尚未实现。

### 事务顺序

```mermaid
flowchart LR
  A[取得本地 gate 与 SQLite 写锁] --> B[核对外部水位和完整数据库摘要]
  B --> C[在外层事务内生成发布或回执]
  C --> D[外部 pending 原子写入并 fsync]
  D --> E[同事务推进数据库 marker 并 COMMIT]
  E --> F[外部 committed 原子确认并 fsync]
  F --> G[向调用方返回成功]
```

发布签名、版本、审计和 ACK 仍使用原实现的事务逻辑，在协调器外层事务内以 savepoint 执行，结果暂存且不提前离开 public 方法。幂等请求若未改变受保护内容则不增加 sequence。所有五个配置读写入口均经过 gate；受保护实例每次重新读取外部文件并核对缓存，缺失/损坏/回退立即停止服务，不使用内存缓存掩盖问题。guard 失败返回空结果，不把已生成但未完整确认的配置或回执交给调用方。

| 中断位置 | 当前恢复规则 |
| --- | --- |
| pending 写入之前，业务校验/签名/审计失败 | SQL 回滚，外部状态未变，可以重新执行 |
| pending 已存在，数据库仍是旧状态（包括 COMMIT 明确报错） | 不能区分未提交与被回滚，拒绝自动删除 pending；实例失效，重开仍拒绝，等待人工恢复可信状态 |
| 数据库已经匹配 pending 的 sequence 与完整摘要 | Open 可把外部水位只向前确认，恢复服务 |
| 最后一次外部确认的 rename/fsync 结果不确定 | 当前实例拒绝继续；重开核对磁盘完整旧/新状态，仅当数据库匹配时完成向前确认 |
| 数据库、水位或内容出现其他不匹配 | 拒绝，不重签、不回退、不抹除记录 |

相同进程 gate 串行化配置请求；外部目录生命周期独占锁限制一个活动 Hub Store owner，不支持多实例/HA。CloseFence 仅释放水位句柄，不关闭调用方的数据库。已有未绑定 Store 对象无法在 marker 激活后继续读写，但原始 SQL/数据库管理员仍可修改数据库，后续受保护请求将发现内容不一致。生产 bootstrap 必须只注入受保护 Store，不能因为没有初始化 marker 就认为未绑定 Store 已有此保护。

本片验证完整数据库旧快照拒绝、保留最新 marker 的内容回退、发布/ACK 水位与幂等、旧对象绕过拒绝、并发发布、每次外部文件检查、目录/实例/key 绑定、弱持久性与目录重叠拒绝；模拟 pending 后、COMMIT 后、两次原子 rename 后故障及延迟外键 COMMIT 失败。测试注入故障和 SQLite 备份不能替代真实断电、文件系统/存储设备可靠性或生产验收。

### 尚未启用与成本边界

当前是 Hub 外部水位框架，Agent 仍依赖已有本地接受水位；没有自动配置应用、换钥或长期离线重同步。全量受保护历史摘要的代价随历史增长，每次请求都需扫描，尚未做大规模性能验收；不能据此宣称生产可启用。生产恢复诊断/信任重建、旧历史迁移、跨密钥升级与备份分离仍待后续。下一片为受保护 Store 的显式初始化/恢复诊断与隔离部署接线验证（含 Docker 目录边界），之后再评估实际启用及活动应用。


## P10.5-E7 · 离线初始化/诊断与受保护接线验证

交付独立 `pierops-config init/check/recover`、受限本地部署清单和工具 Dockerfile；操作说明见 [CONFIG-TOOL](CONFIG-TOOL.md)。只读诊断不会确认 pending 或生成锁；写操作要求实例确认，仍不能重置旧状态。显式装载签名键/用途公钥、文件数据库和外部 Store 的工厂通过同一清单完成，正常 Hub 启动未接入。

增加真正执行的受保护链路测试：清单装载 → 外部 Store → owner/OTP 发布 → 真实 mTLS 拉取/ACK → 外部水位诊断。为避免重置全局 dbcore，PKI fixture 与临时配置数据库隔离，通过同一已验证不可变节点 UUID 绑定；不把此隔离方式宣称为实际部署数据库拓扑。本轮同时发现并修复旧配置 TLS 辅助方法未注册的问题，以及 ACK 对 PKI 完整指纹格式的错误要求；纠正记录见 DEVLOG 091，旧 CI 不能作为遗漏断言的验收依据。

当前产物可在隔离环境运行初始化和诊断，不等于生产配置服务启用。下一阶段补完整受保护启动接线及能力/监控参数应用设计，再处理公钥轮换、安装交付和真实部署验收；不自动开启运行参数应用或修改服务器。


## P10.5-E8 · 正式启动接线与候选同步

Hub 通过本地 `PIEROPS_PROVISIONING_MANIFEST` 显式启用；缺省保留默认关闭。启用时必须使用与主 Hub 相同的数据库、managed PKI 和独立机器 TLS Listener，以及明确的 ServerAuth 根文件。实际票据、当前/历史 Root 和注册 Issuer、ServerAuth 链/根公钥由启动代码独立收集，再与配置 signer 比较；不以 inventory_complete=true 代替实际材料核对。发布签名功能在当前 Delivery-A 尚未实现，清单中显式声明的发布公钥仍由装载器核验。无法枚举系统根时拒绝启用，不退回普通 Store。启动不生成配置键、不迁移配置表、不初始化 Fence；关闭先停止监听，再释放 Fence 与专用 FULL 数据库连接。

Linux Agent 使用 `--provisioning-manifest`（或 AGENT_PROVISIONING_MANIFEST），清单固定独立配置公钥及完整 KeyID、私有候选目录和 2–300 秒同步周期。清单为固定字段顺序 JSON，可有格式空白，不接受未知/重复字段。候选目录只能由显式 `config-init --manifest ... --identity-dir ... --confirm-node ...` 在已有身份下初始化；正常启动只打开并核验，缺失/损坏不重置。mTLS 确认成功后启动一个串行任务，首次立即拉取，后续 ±20% 抖动，失败指数退避且最多五分钟；每次最多30秒，使用同一可自动换证的 mTLS Client。相同 revision 不重复落盘，ACK 失败不删除候选。退出取消任务、等待结束并释放候选锁。状态/公钥/身份和清单路径不得进入远程文件可访问范围；不支持此机制的平台拒绝该可选能力，不影响默认 Agent。

E8 尚不应用参数或改变任何运维能力。正式进程测试入口为 TestFormalHubAgentProvisioning，构建真实 Hub/Agent（含 race），临时 PKI/主库/Fence/目录，Hub 实际 CLI、管理 HTTPS 转发和端到端机器 TLS。Linux CI 执行；macOS 仅执行模块检查并明确跳过该可选 Linux 功能进程用例。进程用例包括默认关闭、启用拒绝、候选自动拉取/ACK、40小时龄临时证书自动换证、重启/断线和冻结，不把测试证书当生产续期证据。后续 E9/E10 在同一入口验证活动应用及回报。

## P10.5-E9 · 最小活动监控覆盖层

Agent 清单末尾可追加 `apply_monitoring:true` 与独立绝对路径 `fence_directory`。两者必须同时配置；省略时仍为候选模式。必须预先创建独立 0700 空目录，运行既有显式 `config-init` 并确认既有 UUID；正常启动只打开，不初始化。E8 候选目录不能直接原地转换为活动模式，首版不提供历史导入或自动信任重建。

活动模式只应用 `monitoring.report_interval_seconds`（1–3600秒）、`monitoring.basic_info_minutes`（1–1440分钟）。requested_capabilities 继续只作本地策略交集预演，绝不改变终端、文件、Docker、Fabric、执行身份、文件根或可信密钥。签名有效仅是必要条件。

生命周期：验签/连续版本 → accepted.json 候选持久化 → 当前参数与策略复核 → active.json 持久化 → 运行时读取完整活动快照。候选 ACK 仍为 accepted_candidate_only。应用错误保留候选水位和原有效活动状态；已过期候选不能激活。活动状态独立保存确切签名信封及激活时间，重启验证节点/密钥/版本/签名，恢复后每次调度仍检查当前有效性与本地策略。

本机基础参数来自本次启动的明确本地 flags/config，原文件不变；覆盖层过期或运行中本地可信状态失效时使用基础监控间隔，保留历史接受水位。Hub 不可达但活动配置仍有效时继续使用。基础 report 的小数秒值也保留，不从候选取回退值。两个参数在同一锁内作为完整快照读取；已有每个上报循环只有一个轮询 timer，不在配置切换时新增 goroutine/timer，不补发过往周期。

Agent 外部 fence.json 绑定 UUID/配置 key ID、操作序列以及候选和活动文件的联合摘要。每次接受/应用先持久化 pending，原子写入目标文件，再持久化 committed；未完成不能返回成功。崩溃后仅允许联合摘要匹配 pending 的向前确认；pending 对应旧文件、旧快照、缺失/替换目录、缺失文件、外部水位回退或损坏均需受控恢复，不自动取消意图或降低水位。普通 Receiver 拒绝 guarded 标记，不能通过旧路径旁路。活跃时持续检查文件及目录绑定；失败关闭配置接收与 ACK，基础监控继续。

候选目录与外部水位必须独立保留、从一般候选备份/恢复集合分离；初始化一半失败也不得删除文件重新开始。首版未提供人工信任重建命令，需要独立审查恢复流程。同 UID/root 协调恢复所有可信状态仍不可检测；目录分离不等于独立备份或远程不可变证明。

Linux 正式进程验收入口继续为 TestFormalHubAgentProvisioning；新增实际 Hub 接收时间间隔、基础信息数据库更新时间、重启以及过期回退断言。macOS 模块测试不能替代这组 Linux 证据，实际验收结果见对应 DEVLOG/CI。

## P10.5-E10 · 独立活动报告与观察界面

新增独立 `ConfigActiveReport`，不改变 `ConfigAck`/`ConfigReceipt`。只接受规范唯一字段的4KiB JSON、无 UUID/客户端时间选择器，实际节点/证书串号/完整指纹与接收时间由受跟踪 mTLS 上下文及 Hub 决定。字段包括 accepted_revision、active_revision、active_envelope_digest、apply_status、effective_monitoring、固定 failure_code。有效参数保留本地小数秒，远程活动监控参数仍严格匹配对应签名发布。

机器端 POST `/api/agent/config/active`；owner GET `/api/admin/config/nodes/:uuid/active`。沿用模式/撤销 gate、owner 会话、请求限额和socket读期限；默认关闭时503，普通管理Listener没有机器活动写入口。Hub 核验候选回执已存在、版本不倒退、活动签名摘要与监控值一致，以及 active/expired 的服务端时间条件。

复用不可变 OperationAudit 的独立 config.active 事件保存状态变更及实际认证归属，并纳入同一外部 Fence 全历史摘要，无新表、迁移器或后台服务。原 config.publish/config.ack 记录和候选面板语义不改。相同报告（含换证后的相同状态）不追加审计；审计中的证书信息是该次状态首次记录的归属。新活动事件存在后，回退到不识别该审计域的旧 Hub 会因水位不匹配而拒绝配置服务，不应单独回退二进制。

Agent 每个新候选的 ACK 失败会重试，确认成功后同进程同版本不反复 ACK；重启重新确认。活动变更立即尝试报告，相同状态最多每15秒报告一次心跳（仍受配置循环周期/退避控制），网络失败不抹本地状态。候选/活动状态损坏时，运行中已知的最后版本可自报 recovery_required，实际调度使用本机基础参数；启动时损坏仍拒绝明确启用的配置功能。

心跳时间是有界（最多1024节点）的 Hub 临时传输元数据，不写入每轮审计；Hub 重启、淘汰或超过10分钟后按可能陈旧显示，直到该节点重新认证报告。持久变更记录不能自动当成当前心跳。节点切换/网络错误/超时/未知字段/非法摘要不得保留旧结果为成功。服务端从已登记签名历史派生候选与活动到期时间，分别展示已发布、已接受、活动版本、候选有效性、活动信封时间有效性、最近心跳与失败代码。

active/accepted_not_applied/expired/apply_failed/recovery_required 是状态自报；状态变更和心跳均不是远程证明，不是运行时内存/磁盘或实际参数的独立可信证明。正式进程测试另行观察 Hub 实际收到的指标时间和基础信息更新时间，证明隔离测试场景的行为，不能推广为任意节点的绝对保证。

性能数据与复现方式见 [测量报告](PROVISIONING-PERFORMANCE-2026-11-30.md)。完整历史摘要随历史规模增长，本轮没有为了加速跳过验签或水位校验。P10.5-F 的换钥/跨钥历史/长期离线及完整发布界面仍未完成；本片完成后停止独立审查，不进入 Executor/P10.6-B/P11/P12。

E10 收尾复核：补版409（本地水位超前或超过16个后继）会明确标记 history_recovery_required，并通过独立活动报告告知 owner；接受水位不重置。已有活动监控若仍有效可继续作为 LKG，过期则本机基础参数。该同步恢复标记仅在完整验签、连续版本与确切 anchor 检查成功后解除，重启后由首次实际同步重新判定；不提供任意跳版或自动信任重建。真正签名/状态不可验证时的恢复代码仍为 local_state_unverifiable，优先于历史恢复提示。

正式交接：[E8–E10 阶段报告](HANDOFF-P10.5-E8-E10-2026-11-30.md)。本片已停止，等待独立审查；动态监控仍为1秒粒度检查，实际周期包含调度/采样/传输开销，报告保留实际接收窗口。

## 2026-12-01 · P10.5-F 实现与运维入口

本节更新此前 E8–E10 的“F 尚未实现”状态：当前源码已有配置密钥生命周期、跨钥历史、长期离线分页与人工恢复、完整轻量预演发布界面及有依据的摘要分配优化。最终验证/未完成真实部署项以 [HANDOFF-P10.5-F](HANDOFF-P10.5-F.md) 为准，不能用规划或源码存在替代 CI/实机结果。

配置服务仍默认关闭；初始部署须先固定独立配置公钥/完整 KeyID，Hub 离线 init 已有主库与独立 Fence，Agent 显式 config-init 确认现有 UUID 和私有状态/Fence，随后才通过受保护本地清单启用正式进程。安装步骤、离线工具隔离容器、所有参数/命令及部署假设见 [CONFIG-TOOL](CONFIG-TOOL.md)；没有自动生成配置私钥/CA 或网络 TOFU。Hub 支持已有 Docker 运行方式，新状态保持独立挂载/备份域。

信任 generation 不等于配置 revision。离线本地管理员凭带外可信策略、完整摘要、理由、实例/节点及预期 generation 授权更新；配置私钥不能自行授权新键。固定原 KeyID 只标识持久域，不让已撤销旧键充当管理根。唯一 active 可签发；overlap 可当前验证/使用，retired/revoked 只核验独立授权的精确原信封历史，不凭 issued_at 接受未知历史。Hub 事务/Fence/config.trust 审计和 Agent trust.json 联合 Fence 保持单调水位，所有配置键与实际当前/历史 CA、票据、ServerAuth 及声明发布键逐次用途隔离。

短 Sync 保留最多16后继的原拒绝边界；长离线恢复逐页固定 anchor/target/完整有序历史摘要/信任 generation，所有原签名通过并且末版当前有效才一次接受最终候选。4096后继/64MiB/30分钟/32累计失败，单后台最多16页60秒、HTTP15秒，进度/预算耐久防回退。中间页不应用/不回执，原 LKG 仍受有效期和当前信任约束。人工 check 逻辑只读，recover 只完成已核实向前目标，discard-progress 只放弃非接受进度且保留受保护理由/摘要审计，不能清身份或水位。

Identity Center 显式读依据后 Draft→Preview→Review→Step-up→Publish：预演不签名/不持久发布，服务端短期绑定完整草稿/用户/节点/base revision/签发键与 generation/期限；最终重复授权和 CAS/期限复核。历史复制为新 revision，原 publish API 为既有受控工具保留原全部授权边界。新页面只用 reviewed-publish，不将普通发布响应当作节点应用成功。

本机基础参数、活动参数及能力 mask 仅为机器身份认证的自报，可能陈旧；未知不推断成功。apply_disabled 明确表示本进程未启用参数应用，磁盘旧 active 不能当作正在生效。能力交集预演不启用任何本机特权。已撤销旧键在未带外更新的离线旧程序中无法被瞬间收回，不能承诺独立离线更新等于全网实时撤销。旧无 Fence 候选须停住等待有证据的迁移设计，本轮不提供删水位升级捷径。

性能/复现与规模限制见 [2026-12-01 测量](PROVISIONING-PERFORMANCE-2026-12-01.md)。P10.5-F 结束后等待负责人及独立审查，不推进安装执行器、Executor、AppAPI/MCP、复杂拓扑或 Gateway。
