# PierOps P10.5-E8–E10 阶段交接 · 2026-11-30

开发执行者：Codex。起始基线 `7620db2a708f2ac06176fdfab8cfdacd6c0d8839`；本轮以当前仓库/源码/文档/实际测试重新核验，不沿用早期聊天认知。结果仅覆盖隔离开发验收，未操作真实 VPS、未生成真实生产 CA。E8–E10 完成后停止推进，等待独立审查。

## 1. 实际实现范围

- E8：Hub/Agent 正式生命周期可选接线、实际信任材料用途检查、默认关闭/启用错误拒绝、已确认 mTLS 单任务同步、抖动/退避/取消与换证复用。普通管理面没有机器配置写入口。
- E9：只应用监控指标上报秒数和基础信息刷新分钟数；候选与活动状态分开，Agent 独立外部水位、原子持久化/读取、重启复核、过期回到明确本机基础参数，接受水位不下降。
- E10：独立活动自报、受保护 config.active 审计、只读 Identity Center 状态、心跳陈旧语义、真实程序行为验收及1/10/50节点合成测量。补版超过16个后继明确需要受控恢复，不自动跳版或清空状态。

requested_capabilities 始终仅作当前本地限制的预演；没有开启终端/文件/Docker/Fabric权限，没有修改执行身份、文件根、Helper socket、TLS/WireGuard私钥或本地策略文件。

## 2. 关键源码与架构决定

| 位置 | 决定 |
|---|---|
| [Hub正式接线](../hub/internal/server/provisioning.go) | 实际主库、managed PKI与显式ServerAuth；实际票据/当前与历史Root/所有登记Issuer公钥清单；只打开已初始化FencedStore |
| [实际CA公钥收集](../hub/internal/pki/provisioning_keys.go) | 包括历史generation与登记/退役Issuer；不以inventory_complete声明替代实际材料 |
| [Agent启动与调度](../agent/server/provisioning.go) | Linux显式清单、目录隔离、当前mTLS、双参数完整快照；默认/候选模式保持原ticker |
| [Agent独立水位/活动状态](../agent/internal/provisioning/active.go) | accepted.json与active.json联合摘要；pending→原子文件→committed；只向前恢复；先耐久后运行可见 |
| [Agent同步](../agent/internal/provisioning/runtime.go) / [补版](../agent/internal/provisioning/sync.go) | 单任务、有界超时/抖动/退避；ACK成功按版本缓存；历史409明确恢复状态 |
| [独立活动契约](../hub/protocol/v2/config_active.go) | 双模块字节一致；不改ConfigAck/ConfigReceipt；无客户端UUID/时间选择器 |
| [活动存储](../hub/internal/provisioning/active.go) / [入口](../hub/web/provisioning/active.go) | 不可变状态变化审计纳入同一Fence；相同状态不增审计；新鲜度为有界临时元数据 |
| [Identity Center](../hub/web/platform/identity.js) | 发布/接受/活动及两类有效期分开；未知、陈旧、过期、失败不渲染为当前成功 |
| [正式进程验收](../hub/internal/provisioninge2e/process_test.go) | 真Hub CLI、真Agent、TLS1.3、测试PKI/SQLite/Fence及实际接收时间；非mock验收 |
| [手动合成测量](../hub/internal/provisioning/performance_test.go) | 完整校验保留；显式运行四场景，原始数据随文档提交 |

Go双模块独立，无新服务/数据库/常驻特权进程或依赖。Hub发布签名私钥、Agent固定公钥、候选/活动目录、外部水位各自受限；root/same UID协调恢复全部可信状态仍无法检测。签名有效与节点报告均不替代RBAC/票据/本地策略/Helper独立判断。

## 3. 提交

| 切片 | 提交 |
|---|---|
| E8主体 | `f5f47db` |
| E8诊断与明确能力投影修复 | `68e7220`、`31382f2`（验收基线） |
| E9 | `209c814` |
| E10主体 | `28cce9e` |
| E10历史恢复收尾 | `01e522b` |
| 跨模块进程测试禁用结果缓存 | `d812562`（本轮代码验收基线） |

DEVLOG 093–099逐步记录实现、失败、修复与验证。无强推、回退或覆盖既有开发成果。

## 4. 各阶段验证

| 环境/切片 | 实际结果 |
|---|---|
| E8 Linux | CI #62 四项成功；正式进程测试实际执行96.640秒 |
| E9 Linux | CI #63 四项成功；正式进程测试实际执行221.520秒 |
| E10 Linux | d812562 / CI #65 四项成功；正式进程249.13秒，含17版差距与重启后未知心跳；全部测试禁用结果缓存 |
| macOS | 新/受影响Agent provisioning/server/protocol及Hub provisioning/web provisioning/machine/router/protocol/server race通过；vet（含Windows Agent）/fmt/protocol/ui通过；UI场景7项通过 |
| macOS完整检查边界 | make test存在未修改jsruntime模块的Darwin进程指标/路径别名失败及一次machine目录清理竞争；一次完整并行race中正式Agent能力等待超时，单独完整machine生命周期race通过。未删测试或降低断言，不宣称macOS全套绿色 |
| Docker | 本机引擎不可用；离线工具镜像由每阶段远端容器job验证非root、无网络、只读根/drop-all/no-new-privileges；不等同真实挂载卷或Hub容器部署端到端验收 |
| 公开检查 | 本地相同规则的当前树/全部可达历史扫描零发现；远端执行原make check-public |

make test/test-race使用-count=1，避免跨模块/CLI源码不属于父测试正常依赖时误用旧结果。原Fabric三节点Linux netns及配置工具容器任务保留，未扩大安全测试跳过范围。

## 5. 正式程序端到端证据

明确注册的 TestFormalHubAgentProvisioning 实际执行：默认关闭、错误pin/缺Fence/旧库/权限拒绝 → 管理员注册 → 真Agent enroll/config-init → 40小时龄测试证书自动续期 → 本机7秒报告 → owner发布 → 独立验签/候选落盘/候选ACK → 真报告2秒/基础信息1分钟 → 独立活动报告/审计与owner读取 → Hub断开/恢复 → Agent重启仍2秒 → 后继4秒 → 到期回本机7秒/3分钟且水位2保留。

新增拒绝检查：错误活动参数409、客户端自选UUID400、Legacy凭证400、冻结后配置/活动拒绝；同状态10秒空闲审计不增长。暂停隔离Agent并重启Hub，确认旧审计不会变成新心跳；连续发布17版后恢复Agent，报告history_recovery_required、保留原候选水位，不接受任意跳版。

实际Linux进程日志摘录（原始出处见下一节）：

```text
PASS TestFormalHubAgentProvisioning (249.13s)
local base seven-second cadence: 4 actual reports, receive window=22.982503609s
signed two-second cadence: 4 actual reports, receive window=7.999273604s
actual basic-info refresh gap=1m1.803357603s
AGENT_IDLE wall_seconds=10.003 total_agent_cpu_seconds=0.080 rss=55556 kB activity_audit_growth=0
restart restores active two-second cadence: 4 actual reports, receive window=8.000102785s
second signed four-second cadence: 4 actual reports, receive window=13.002594682s
expiration restores seven-second local base: 4 actual reports, receive window=22.997267s
```

每个窗口包含4个真实接收样本、3段间隔；仍沿用1秒调度检查，实际包含调度/采样/传输开销，没有硬实时或精准秒表承诺。观察证据与配置目标一起保留，不能只看字段即宣称精确定时。

Agent空闲CPU/RSS包含普通监控及race二进制开销，仅为该测试进程总量，不能全部归因于配置同步。UI另有合成API的浏览器点击/排版检查，已与以上真实程序验收分开。

## 6. GitHub Actions原始链接

- [参考基线 #59](https://github.com/realLeoKnox/pierops/actions/runs/46420256423)
- [E8最终 #62](https://github.com/realLeoKnox/pierops/actions/runs/46430200188)
- [E9 #63](https://github.com/realLeoKnox/pierops/actions/runs/46431318936)
- [E10最终 #65](https://github.com/realLeoKnox/pierops/actions/runs/46436663794)

E8 #60/#61的真实进程失败已在DEVLOG094/095记录并修复，不能作为通过证据。E10主体 #64被后续收尾提交替代，不拿它代替#65结果。

## 7. 性能数据

完整方法、四场景、CPU/内存/空闲开销和原始字段见 [测量报告](PROVISIONING-PERFORMANCE-2026-11-30.md) 及 [原始数据](measurements/provisioning-2026-11-30.txt)。

50节点×10版场景：发布P95 29.986ms、读取P95 8.501ms、ACK P95 29.508ms；五轮Sync+幂等ACK+同状态活动报告的CPU12.039秒、审计增长0；测试进程累计峰值RSS30,343,168bytes。50节点×1版对应空闲CPU1.711秒，明确显示历史扫描成本。

这是单次本机合成测量，1×1只有一个发布样本，无生产容量承诺或统计置信区间。实际Agent缓存成功ACK并限频同状态心跳；测量的每轮三类API工作量仍保留全部安全检查。建议50节点/较长历史先使用60秒以上配置周期，后续独立审查分配/扫描优化，不绕过认证、验签或外部水位。

## 8. 已知限制与未完成事项

- 活动报告是认证节点自报，不是远程证明；心跳不持久化，重启后未知/陈旧。
- 配置固定公钥轮换、跨密钥历史、长期离线重同步、完整管理发布界面、人工信任重建尚未完成。
- Hub和Agent单活动owner；不检测root/same UID协调回滚全部可信状态。独立目录不等于独立备份。
- 完整历史校验成本随历史增长；合成数据未包含普通审计流量、网络/TLS和真实磁盘/多租户负载。
- 动态监控保留1秒调度粒度，实际周期包含采样/传输开销；细粒度定时优化未开展。
- Linux可选能力；未提供非Linux安全存储替代，不影响默认关闭的普通Agent。
- 真实环境自动续期、主动撤销、多节点身份隔离、Fabric公网及Peer撤权、交互终端/上传续传、灾难恢复继续待验。
- 仓库未发现后续真实续期记录；2026-11-29记录的叶证书原定2026-12-02 14:02:14（UTC+8）到期，Issuer/ServerAuth约2026-12-06到期。需负责人核查，不能从本轮临时PKI续期测试推断真实节点已续期。本轮不访问服务器。

## 9. P10.5-F准入评估

E8–E10建立了最小隔离运行闭环。应先由独立审查确认实际信任清单、活动/候选水位与恢复语义、活动报告证明边界和性能成本，再单独批准P10.5-F的换钥/跨钥历史/长期恢复。当前不宣称P10.5全部完成，也不自动开始F。

## 10. 后续P10.6前置条件

尚不能据此批准P10.6-B及安装执行器。现有plan-install仍仅计划预演；P10.5-F、独立审查、真实部署生命周期/恢复验收仍未闭合。Executor v0.2继续冻结，未开展EX0–EX6、P11/P12、App API或MCP Adapter。本轮完成后停止，等待项目负责人审查。
