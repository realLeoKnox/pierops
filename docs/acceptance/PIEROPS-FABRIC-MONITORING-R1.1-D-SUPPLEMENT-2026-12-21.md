# PierOps Fabric Monitoring R1.1 D 补轮报告（自然两轮完整采样）

- 被验提交：`c53cc629e7477e1a66658be4dd0d6d5d108050c9`（分支 `feature/fabric-batch-inspection`；任务书提交 bd9aec1）
- 执行人：Muse；复核人：Codex（Leo 指定交复核）
- 授权范围：Leo 2026-12-21 01:01（Asia/Shanghai）知悉 execution-risk 后明确确认处理 c53cc62 代码；此前授权使用其测试机器、浏览器与 VPS 做隔离验收。隔离环境、独立测试 Hub、空库、测试 owner；不修改被验源码、不合并 main、不操作现网、不连接真实通知渠道、不外发。本报告未推送仓库。
- 起止时间（UTC）：2026-12-20T17:03Z（构建）– 2026-12-20T17:30Z（E 清理完成）。D 自然观察 17:12:26Z–17:29:14Z，真实等待，未手动触发巡检、无 Fabric 页面打开、只读 API 观察。
- 结论：**D 补轮 PASS。** 后台计划 15 分钟 2 轮，两轮均为 `completed`、采样覆盖 samples 2/2；`next` 间隔、第二轮准时领取、归零与无第三轮均成立。原 D 第二轮 partial 的完整采样覆盖缺口已由本补轮补齐。

## 环境重建（与 R1.1 B 同法）

- 默认镜像（`Dockerfile.hub`，真实前端、通知关闭构建）`sha256:6d9d931c…`，尺寸与 B 一致；Agent/Helper/PKI 同提交构建，三个二进制 SHA256 与 B 逐一相同。
- 隔离 Hub 单容器、单调度，管理/mTLS/enrollment 三端口仅绑回环，空库；首次启动 `PIEROPS_FABRIC_PAUSED=true`（17:07:17Z），install+login 后 overview `paused=true`、networks 为空；geoip 与全部通知关闭、`notification_method=none`；随后以 `paused=false` 重启（17:09:19Z）做 setup。D 启用前 patrol version=0、remaining=0、runs 为空，notices 策略 disabled、queued=0。
- 隔离 PKI：root CA 仅存本地，issuing slot 部署于隔离 Hub；ServerAuth 独立 CA、leaf SAN 为回环地址。core 与 spoke 经 grant 注册（证书有效期 3 天），spoke 经执行端 SSH 隧道到达 Hub。
- 星型网络 r11-star（10.99.0.0/24、接口 pf9、核心+边缘双成员）：双边 keygen，plan base 7 → target 8，apply committed、revision=8，双边 Peer 与 WireGuard 握手正常。owner 手动核对保存预检快照 #1：revision=8、members=2、samples=2（17:12:01Z）。
- 隧道稳定性（针对原 D partial 疑因）：本轮双隧道均由监督进程保活（SSH ServerAlive 10s×3、断开 2s 自动重连），隔离 Agent 亦带重启监督、重连间隔 3s。D 开始前实测分别杀掉两条隧道的 SSH 子进程，均约 2s 自动重连、spoke Agent 约 4s 恢复连接；D 观察期内隧道零退出、只读心跳全程正常。

## D 补轮结果

| 轮次 | outcome | samples | 快照 | started (UTC) | finished (UTC) |
| --- | --- | --- | --- | --- | --- |
| run #1 | completed | 2/2 | #2 | 2026-12-20T17:12:50.036Z | 2026-12-20T17:12:50.406Z |
| run #2 | completed | 2/2 | #3 | 2026-12-20T17:27:50.037Z | 2026-12-20T17:27:50.437Z |

- 授权启用：17:12:26Z，minutes=15、rounds=2，plan version 0→1、remaining=2、revision=8。
- 第一轮由后台调度自然领取（启用后约 24s，调度周期内）；完成后 remaining=1、version=2，`next` = 第一轮 finished 整秒 + 900s（即 17:27:50Z），间隔严格 15 分钟。
- 第二轮 started 不早于 `next`、延迟约 0.04s，准时领取；完成后 remaining/running/next/until 全归零、version=3。
- 其后继续只读观察至 17:29:14Z（两轮完成确认后 >70s、超过 2 个调度周期）：无第三轮、无新快照（快照止于 #3），revision 仍为 8（无网络写），notices=false、queued=0、delivery_issues=0。
- 证据日志：`logs/D-supplement-natural-two-rounds.log`、`logs/D-supplement-tunnel.log`、`logs/D-supplement-sampling-gate.log`、`logs/D-supplement-instance.log`（原始日志含未脱敏细节，留受限目录，不外发）。

## 与原 D 对比

| | 原 D（2026-12-20） | D 补轮（本报告） |
| --- | --- | --- |
| 第一轮 | completed、samples 2/2 | completed、samples 2/2 |
| 第二轮 | **partial、samples 1/2** | **completed、samples 2/2** |
| next 间隔 | finished 整秒 +900s | finished 整秒 +900s |
| 第二轮领取 | 准时（延迟 <1s） | 准时（延迟约 0.04s） |
| 归零/无第三轮 | 成立 | 成立 |
| 观察期隧道 | 执行端重启致 SSH 隧道中断，spoke 采样缺失疑与此有关 | 监督保活+自动重连，观察期零中断 |

调度语义两轮一致；补轮在隧道稳定条件下取得第二轮完整采样，支持原 D partial 为观察环境中断所致、而非调度或采样逻辑缺陷的判断（该归因仍为推断：原 D 中断与缺失采样的因果未被直接记录）。

## 过程备注

- apply 首试被上轮 R1.1 清理残留拦截：双机各残留一条指向隔离网段的 ip rule（priority 10009）与 pf9 的 nftables 表，Helper fail-closed 拒绝接管。核实为上轮隔离残留后仅删除该规则与该表（现网 pf0 未动），重试 apply committed。此为上轮 E 清理的遗漏项，本轮清理已逐项核对该三项（接口/规则/表）双机均无残留。
- 本轮未做浏览器对照（C1/C2 已在 R1.1 主报告通过），未启用通知，未触碰现网 Agent 与 pf0（仅只读确认 active/存在）。

## E 清理确认（17:30:16Z 完成）

清理前 API 核对：remaining=0、running=0、next=0、notices=false、queued=0，无在途任务。已删并逐项验证：

- 隔离 Hub 容器与镜像（构建机与核心机两处均无残留镜像/容器）；
- SSH 隧道监督进程与连接、enrollment TLS 代理（相关回环端口双机与执行端均已释放）；
- 隔离 Agent/Helper 进程与监督脚本、pf9 接口、隔离 ip rule 与 nftables 表、隔离目录（双机）；
- 本地测试 owner 凭据、隔离 root CA 与临时构建/证书文件。
- 现网确认：双机现网 `pierops-agent` 均 active，pf0 接口存在未动；现网 Hub 未操作。

合并与上线由 Leo 另行决定。
