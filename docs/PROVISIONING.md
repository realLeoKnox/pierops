# P10.5 · 期望配置框架

状态：2026-11-29 首轮骨架。负责人要求先搭框架，本轮只实现本地草稿验证与能力预演；未接通签名、数据库、HTTP/RPC、配置写入或后台自动应用。现有 mTLS/RBAC/票据/Local Policy/Net-helper 行为不变。

## 模块边界

```text
hub/protocol/v2/provisioning.go     实验性配置草稿契约
agent/protocol/v2/provisioning.go   独立模块中的逐字副本，protocol-check 防漂移
hub/internal/provisioning/         Prepare：校验快照，输出 unsigned_draft
agent/internal/provisioning/       Plan：计算能力交集，输出 preview_only
```

目前可执行的只有纯函数预演：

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

草稿解码限制 64 KiB，拒绝未知字段及多份串联 JSON；不把 JSON 反序列化结果当作可验签的规范字节。本轮尚未定义签名编码，也不承诺原始 JSON 重复键的唯一性验证。正式接入前必须确定字节格式和严格解码规则。

不允许草稿携带 Token、TLS/WireGuard 私钥、CA、服务端地址、本地目录白名单、执行用户、Docker/helper socket。网络意图继续交给现有 Fabric 编排和票据链，不在普通配置中直接下发内核写命令。

预演有效能力为请求 ∩ 本地上限 ∩ 环境支持，同时返回被阻止的请求能力。结果固定 `signature_verified=false`、`apply_supported=false`，不替代 RBAC、单次操作票据或 helper 复核，不用于运行时能力公告。

## 后续实现顺序

| 步骤 | 归属与产物 | 接入前关口 |
| --- | --- | --- |
| P10.5-A（本轮） | 契约、Hub 草稿、Agent 能力预演 | 双端协议一致、目标/版本/时间/权限边界测试 |
| P10.5-B | Hub 独立配置签名器、Agent 固定信任验证器 | 独立密钥/签名域、规范字节、篡改/错钥/跨节点拒绝；不能复用票据或 CA 私钥 |
| P10.5-C | Hub revision 存储、管理员草稿发布与审计 | 数据库 CAS 与审计同事务；发布失败不可留下已可获取的孤立版本 |
| P10.5-D | mTLS 配置拉取与状态确认适配器 | 身份来自真实 mTLS，节点只读取自身配置；管理发布沿用 RBAC/二次验证/同源约束 |
| P10.5-E | Agent 固定根状态存储、候选/活动指针、last-known-good | 持久防重放、原子落盘、重启恢复、本地策略复核；未知/越权意图不得扩大权限 |
| P10.5-F | 管理预演界面、确认结果及公钥轮换 | 签名信任更新、回滚用新 revision 表达、断线及失败恢复验收 |

未来层次为 `Hub Store → Config Signer → mTLS Adapter → Agent Verifier → State Store → Applier → Status Reporter`。只在对应步骤需要时新增模块与迁移，不先创建空表、返回伪成功的 API 或占位后台任务。配置公钥的初始可信固定及轮换必须独立设计，不能因 Enrollment 返回了某个公钥就自动信任它。

下一个实际开发切片为 **P10.5-B 签名与验证**，完成后再接存储和网络。P10.4 实机尚未覆盖的生命周期测试仍保留在 [验收报告](ACCEPTANCE-2026-11-29.md)，不因框架推进而变为已完成。
