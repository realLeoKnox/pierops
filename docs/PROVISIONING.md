# P10.5 · 期望配置框架

状态：2026-11-29 已完成 P10.5-A 草稿/能力预演与 P10.5-B 内存签名/固定公钥验证。未接通数据库、HTTP/RPC、配置写入或后台自动应用。现有 mTLS/RBAC/票据/Local Policy/Net-helper 行为不变。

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
| P10.5-C | Hub revision 存储、管理员草稿发布与审计 | 数据库 CAS 与审计同事务；发布失败不可留下已可获取的孤立版本 |
| P10.5-D | mTLS 配置拉取与状态确认适配器 | 身份来自真实 mTLS，节点只读取自身配置；管理发布沿用 RBAC/二次验证/同源约束 |
| P10.5-E | Agent 固定根状态存储、候选/活动指针、last-known-good | 持久防重放、原子落盘、重启恢复、本地策略复核；未知/越权意图不得扩大权限 |
| P10.5-F | 管理预演界面、确认结果及公钥轮换 | 签名信任更新、回滚用新 revision 表达、断线及失败恢复验收 |

未来层次为 `Hub Store → Config Signer → mTLS Adapter → Agent Verifier → State Store → Applier → Status Reporter`。只在对应步骤需要时新增模块与迁移，不先创建空表、返回伪成功的 API 或占位后台任务。配置公钥的初始可信固定及轮换必须独立设计，不能因 Enrollment 返回了某个公钥就自动信任它。

下一个实际开发切片为 **P10.5-C 版本存储与事务 CAS**，之后接网络；正式密钥装载、初始可信固定和持久防重放需在运行时接入前完成。P10.4 实机尚未覆盖的生命周期测试仍保留在 [验收报告](ACCEPTANCE-2026-11-29.md)，不因框架推进而变为已完成。

## P10.5-B · 配置签名与已验签预演

新增双端 `protocol/v2/config_signature.go`、Hub `internal/provisioning.Signer`、Agent `internal/provisioning.Verifier`。它们不在 Hub/Agent 启动时初始化，也未产生真实配置密钥。

- Ed25519 使用独立域 `pierops-config-v1\x00`，签名正文为域 + 完整 KeyID + NUL + 规范载荷。KeyID 为 `config-ed25519-sha256:` + 公钥完整 SHA-256，不复用短票据指纹。版本当前只允许 1，不做降级兼容。
- SignedConfig 固定顺序为 version、key_id、payload、signature；payload 是规范草稿 JSON 的无填充 base64url，signature 为同编码的 64 字节签名。草稿字段以 Go 固定结构顺序输出、整数用十进制，能力排序且空集输出 []。这不是通用 JSON canonicalization 标准。调用方用 json.Marshal 生成完整 envelope，接收端要求逐字一致，不允许 pretty print 或末尾换行。
- 接收 envelope 上限 128 KiB、解码载荷上限 64 KiB。签名验证后再解码载荷，并按固定结构重新编码比较实际字节；重复/未知/遗漏字段、null、替代编码、未排序能力、空白或尾随数据都被拒绝。验签前不会信任其中的 UUID 或 revision。
- Hub 构造器复制独立私钥，检查 seed/public 一致性，可传入现有票据/CA/发布公钥作禁止复用列表；无法仅凭一把裸密钥证明其从未被其他子系统使用。正式装载器必须收集这些公钥并执行独立用途检查，不得传空列表后宣称已保障部署密钥隔离。Signer 仍对目标、revision 和有效期复核，签名成功不是事务发布。
- Agent 构造器复制带外提供的固定配置公钥，不从 envelope 接收新公钥，不将票据公钥/Enrollment 返回值自动当作配置根。可信固定/轮换流程尚未实现，启动配置也没有新增自动信任开关。
- VerifyAndPlan 成功才返回 `signature_verified=true`、`mode=verified_preview_only`，仍为 `apply_supported=false`；能力继续受本机及环境交集限制。原始 Plan 继续明确未验签。验证基于调用方的 revision 快照，尚无持久防重放、撤销、事务或崩溃恢复保证。

当前闭环：`Prepare → Signer.Sign → JSON → Verifier.VerifyAndPlan → verified preview`。该闭环由隔离测试验证，未通过真实 mTLS 传输，也未上线服务器。配置签名不代替 RBAC、本地策略、短期单次票据或独立 Helper。
