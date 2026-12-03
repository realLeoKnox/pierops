# P10.5-F Secure Provisioning 交接 · 2026-12-03（测量/代码验收：12月1日）

**P10.5-F 功能实现与隔离验收完成，交付负责人及独立审查；不代表真实部署验收或生产安全保证。** 起始基线 `26a08c0509a60758ff40cf6dcd29228e7e6075a8`。只以当前源码、文档和实际结果接管；未访问真实 VPS，未创建生产 CA。Executor v0.2 保持冻结。

## 1. Section 0 复核

实际发现一项阻塞：配置服务只在启动时校验用途清单，后续新增历史 CA 可能重用配置键而未被已运行服务拒绝。`e3c52fc` 改为每次配置操作重新读取实际当前/历史 Root、登记 Issuer、票据、ServerAuth 及声明发布公钥，并保留原 PKI/机器 gate；独立真实程序动态引入用途冲突必须503，移除测试材料后恢复，不能重置 Fence。CI #67 四项通过。

复核保留 accepted/active 联合状态、防回滚/崩溃只向前、过期基础参数、重启原验签、默认关闭、活动报告身份归属/陈旧语义和全部 -count=1 入口；没有制造额外空问题或无关重构。

## 2. 实际实现范围

F1 独立离线配置信任生命周期及原签名跨钥历史；F2 固定分支的有界分页恢复、耐久预算、只读诊断/向前恢复/审计式进度放弃；F3 owner 草稿→预演→复核→二次验证→签名发布及新 revision 回退；F4 剖析、最小扫描分配优化、五规模测量与正式 Release 模式工作流；F5 扩展同一个实际 Hub/Agent 进程入口覆盖错过轮换窗口、退役/撤销键、两页历史和新 revision 回退。

仍只动态应用两个监控参数，未远程开启本机特权、改变执行身份/文件根/Helper/WireGuard/TLS 私钥，未新建 UUID。Go 双模块、SQLite、原 mTLS/票据/RBAC/本地策略/Net-helper 保留，无新服务/依赖/第二套 PKI。

## 3. 换钥架构与信任假设

普通配置签发权不能更新信任。首版使用**独立本地管理员、可信带外交付**的公开策略文件，确认实例/现有节点 UUID、旧 generation、理由及完整 SHA-256；摘要自身不证明来源。固定最初完整配置 KeyID 只绑定持久域，不成为已撤销键的自授权根。

唯一 active 允许 Hub 签发，overlap 可当前验证/使用，retired/revoked 只验证独立授权的确切 `(node,revision,envelope digest)` 历史。不得仅凭旧键的 issued_at 信任未知回溯签名。Hub 原 Fence 事务授权 config.trust 审计/精确历史，Agent trust.json 纳入原独立 Fence，重新核验接受/活动，generation 与 revision 均不下降。旧键/旧 pin 不得忘记，retired/revoked 不可复活。

离线操作和正式进程互斥，换钥需要停服/带外维护；Hub 选择新私钥但维持原 trust_id。旧私钥丢失可用固定原公钥通过既有 Fence 管理，不能新建/重置历史。未知旧键节点须先升级/离线装信任；离线旧节点的本地信任不能由 Hub 瞬间收回。普通配置能力、系统 root/同 UID 协调恢复所有独立状态不在该机制保证内。

## 4. 长离线与人工恢复

原短 Sync 16 后继拒绝仍保留。新 mTLS recovery 固定原 anchor、target revision/摘要、全有序历史摘要、trust generation 和 cursor；后续发布不移动目标。所有原签名、退役/撤销精确 pin、连续历史及最终仍有效/可授权/本地策略验证通过，才一次接受最终候选。中间页不接受/应用/回执；原有效 LKG 继续受约束，过期仍本机基础参数。

预算4096后继/64MiB/30分钟/32累计失败，单后台16页60秒、单HTTP15秒；进度纳入独立 Fence，原页摘要命名，网络前耐久记账，重启重验。只在新清单持久替换后清理旧受保护引用且摘要吻合的页，不扫描其他文件。

`config-check` 逻辑只读并解释进度/预算/信任/证据；`config-recover` 只完成确切 pending-forward 并留理由/时间/原序列/摘要；`config-discard-progress` 确认精确进度摘要，先保留复核记录再放弃非接受进度。不提供 force-reset。离线 trust/discard 管理打开拒绝任何 pending，不顺带修复别的提交；正常运行仍可完成原安全向前恢复。

缺失可信 anchor/材料、pending-old、独立状态协调丢失需带外审查/可信备份或明确新身份，不承诺无人值守自愈。无独立 Fence 的遗留候选不能删水位升级；本轮没有无证据迁移捷径。具体命令见 [CONFIG-TOOL](CONFIG-TOOL.md)。

## 5. 管理界面

Identity Center 显式读取依据、编辑两个参数、能力交集自报预演、差异/有效期/签发键与角色、120秒内复核、UUID/二次验证/幂等发布；历史复制成为下一 revision，不重放旧签名。服务端最多128份不可变短期引用，绑定用户/节点/完整 proposal/已知机器状态审计/信任/期限，签发瞬间重验截止，CAS 和全部业务授权保留；重启刷新预演。

本机基础参数/能力/活动均为机器身份认证的自报或未知，不是证明，可能陈旧；apply_disabled 明确本进程未 opt-in，不能拿旧 active.json 声称当前应用。前端不保存/传送预演 TOTP；最终头部传送后清除。原受控 `/publish` 保留原授权边界，新页面只用 `/review-publish`，不把旧 API 当作已经页面复核。

桌面与390×844手机真实 HTML/JS 检查通过，页面无横向溢出；这些浏览器数据为隔离模拟，真实业务授权由 Go HTTP 和实际 CLI 进程另外验证，不能混用证据。

## 6. 关键源码

| 位置 | 内容 |
|---|---|
| `hub/internal/provisioning/{trust,recovery,review,inventory,fence}.go` | 信任/精确历史、固定分支恢复、预演发布、动态用途、独立持久校验 |
| `hub/internal/pki/provisioning_keys.go` | 实际历史用途材料、离线 PKI shared gate |
| `hub/cmd/pierops-config/trust_cli.go` | trust-plan/update/export 与明确确认 |
| `hub/web/provisioning/{review,recovery,active}.go` | owner/step-up 与独立 mTLS 入口、自报 |
| `hub/web/platform/identity.{html,js}` | 轻量编辑、差异复核、状态/回退 |
| `agent/internal/provisioning/{trust,recovery,review,active,runtime,activity}.go` | 联合 Fence、耐久恢复、只读诊断、严格管理打开与实际 opt-in 自报 |
| `agent/cmd/config_{trust,review}.go` | 明确离线管理 CLI |
| 双端 `protocol/v2/config_{trust,recovery,sync,active}*` | 镜像契约及相同断言，原 ACK 不变 |
| `hub/internal/provisioninge2e/{process,profile}_test.go` | 明确注册的真程序/Release 模式入口 |
| `.github/workflows/{ci,provisioning-profile}.yml` | 原四任务及手动非 race 测量 |

## 7. Git 提交

| 切片 | 提交 |
|---|---|
| Section0 | `e3c52fc` |
| F1 | `5ee96c4` |
| F2及独立修正 | `183be5e`、`47d0e3c`、`8047112` |
| F3 | `dec06d9` |
| F4及规范测量清单修正 | `e8d3e6d`、`7381bac` |
| F5源码/最终文档 | `371f6bb`，预演状态绑定 `f7c8ac9`，正式用例同步 `1ed3733`；CI #77 四项通过 |

DEVLOG101–108逐步记录；无强推、回退已有成果、删除测试或扩大跳过范围。私钥/DB/实际部署清单/凭据没有提交，代码提交的原始公开检查已在CI #77通过；本次仅补充文档和脱敏测量记录。

## 8. 实际验证与 CI

- [Section0 #67](https://github.com/realLeoKnox/pierops/actions/runs/46564446120)：四项通过。
- [F1 #68](https://github.com/realLeoKnox/pierops/actions/runs/46567034622)：四项通过，实际 CLI A→B，正式程序294.47秒。
- [F2最终 #71](https://github.com/realLeoKnox/pierops/actions/runs/46570650467)：四项通过，真 Agent 两页原证据到v19及冻结保持；#69旧冻结比较基线与#70真实TLS观察时钟失败均有独立修正，不作为成功证据。
- [F3 #72](https://github.com/realLeoKnox/pierops/actions/runs/46571671387)：四项通过，正式程序未签名预演→owner reviewed-publish。
- [F4 #74](https://github.com/realLeoKnox/pierops/actions/runs/46573004501)：四项通过；#73被规范测量清单修正替代/取消，不计通过。
- 正式非race Release [运行3](https://github.com/realLeoKnox/pierops/actions/runs/46575120289)：361.98秒通过，含A撤销/B退役/C签发、原水位2跨键两页恢复19、新C签名20回退并观测真实报告；运行2亦通过，旧运行1不是通过证据。
- F5最终Hub代码 [CI #77](https://github.com/realLeoKnox/pierops/actions/runs/46575820370)：四项全绿，正式进程282.05秒通过；包含新的机器状态依据绑定及等待新信任报告。#75/#76被收尾提交替代，取消不计通过。

本地：完整 make test-race、vet（双模块及Windows Agent）、fmt/protocol/ui（12项）、vuln（双端零已知漏洞）、Agent全量测试通过。macOS make test 的 Hub 仍有两项原 jsruntime 失败：Darwin不支持process metrics、CommonJS临时目录/var别名边界；未改这些模块或降低断言，Linux最终全量测试及race已由CI #77通过。原三节点Linux netns和隔离离线工具容器四任务保留，结果缓存禁用。

[正式程序原始时窗](measurements/provisioning-f5-ci77-2026-12-01.txt) 保留目标及实际接收间隔。监控仍有1秒调度粒度，不能把“目标2秒”写成硬实时保证。

安全矩阵由实际进程/真实TLS适配、受保护真实SQLite/文件回归共同覆盖：错误key/signature、跨节点、重放、旧trust/DB/accepted/active/progress快照、撤销精确历史/未知伪造、分叉/故障/预算、owner/step-up/origin/CAS/幂等、能力不可扩大、续期/冻结/撤销及默认关闭。没有把所有底层故障都伪称为正式程序内的确定性掉电；边界由实际私有磁盘故障钩子回归验证。

## 9. 性能

[完整报告及原始数据](PROVISIONING-PERFORMANCE-2026-12-01.md)。单次同workload 50×10：分配约降40.0%、主CPU约降20.7%，读取P95 8.220→6.143ms；发布P50未改善。五规模实际578.02秒；40并发请求/场景失败0，相同状态审计增长0，RSS累计峰值约36.24MB。

这些是受保护Store合成结果，非真实API/公网容量；保留完整历史所以50×50读取P95仍28.958ms。正式非race Agent已实测默认/候选/活动/断网各10秒和空闲60秒：采样峰值14120–17724KiB（默认14688KiB），60.143秒空闲CPU0.180秒；普通监控包含在内，短窗口/CPU时钟量化不能解释为净增开销。见原始Release记录，不沿用race RSS。建议较长历史60–120秒同步并结合实际负载观察。

## 10. 风险与限制

- 离线管理员与可信带外交付是明确假设；不能靠普通配置私钥或文件自报摘要授权信任。
- 离线旧程序不能即时全网撤销；root/同UID协调回退全部独立状态不在本地Fence保证内。
- 策略最多32键/65536 pin/8MiB；恢复4096后继/64MiB/30分钟/32失败；人工复核最多32记录，耗尽需单独审查，不静默删历史/撤销。
- 无Fence遗留候选、缺anchor/备份、pending-old没有强制重置；安装前必须明确状态/备份分域。
- 机器自报不是证明，未知/旧报告不代表当前成功；只有两个低风险监控参数可应用。
- 完整历史校验成本随规模增长，Store合成与单机Release样本无生产容量保证。Hub完整容器挂载/真实多节点部署未由离线工具容器检查替代。

## 11. 真实环境未验收项

没有真实VPS操作/生产CA，没有从隔离测试推断真实续期。当前仓库仍未找到2026-11-29之后的实机续期/轮换证明：[原验收](ACCEPTANCE-2026-11-29.md) 的叶证书原定 **2026-12-02 14:02:14（UTC+8）**、Issuer/ServerAuth约 **2026-12-06** 到期；截至2026-12-03，原定叶证书到期日已过，仓库仍无实际续期证明，应核查真实证书，不能据此直接断言当前节点已过期。真实公网多节点Fabric、Peer撤权、完整灾难恢复及实际Docker卷/升级验收仍独立待办。

## 12. P10.5代码交付判断

满足本轮有条件代码交付要求：F1–F5实现、Linux原四项CI和非race正式程序验收通过，开发/运维/性能/恢复说明及原始证据齐备。可以提交负责人及独立安全审查；不能据此自动部署、宣称生产安全或关闭真实多节点/灾难恢复验收。macOS两项原平台失败、离线信任维护及恢复/规模限制继续保留。

## 13. P10.6准入与停止

仅为后续负责人/独立审查准备基础。P10.6-B可信发布/安装执行器、Executor EX0–EX6、P11/P12、AppAPI/MCP未执行；Executor v0.2未修改。本轮功能开发停止，仅完成本交接文档提交与CI核验，随后等待负责人及独立审查，不因CI通过自动获得部署或下一阶段执行准入。
