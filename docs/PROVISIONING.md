# P10.5 · 期望配置框架

状态：2026-11-29 已完成 P10.5-A 草稿/能力预演、P10.5-B 内存签名/固定公钥验证，以及 P10.5-C 内部事务版本存储。存储需显式初始化，尚未接入 Hub 启动、HTTP/RPC、Agent 配置写入或后台自动应用。现有 mTLS/RBAC/票据/Local Policy/Net-helper 行为不变。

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
| P10.5-D | mTLS 配置拉取与状态确认适配器 | 身份来自真实 mTLS，节点只读取自身配置；管理发布沿用 RBAC/二次验证/同源约束 |
| P10.5-E | Agent 固定根状态存储、候选/活动指针、last-known-good | 持久防重放、原子落盘、重启恢复、本地策略复核；未知/越权意图不得扩大权限 |
| P10.5-F | 管理预演界面、确认结果及公钥轮换 | 签名信任更新、回滚用新 revision 表达、断线及失败恢复验收 |

未来层次为 `Hub Store → Config Signer → mTLS Adapter → Agent Verifier → State Store → Applier → Status Reporter`。只在对应步骤需要时新增模块与迁移，不先创建空表、返回伪成功的 API 或占位后台任务。配置公钥的初始可信固定及轮换必须独立设计，不能因 Enrollment 返回了某个公钥就自动信任它。

下一个实际开发切片为 **P10.5-D 管理发布与机器拉取适配器**；正式密钥装载、初始可信固定和持久防重放需在运行时接入前完成。P10.4 实机尚未覆盖的生命周期测试仍保留在 [验收报告](ACCEPTANCE-2026-11-29.md)，不因框架推进而变为已完成。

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
