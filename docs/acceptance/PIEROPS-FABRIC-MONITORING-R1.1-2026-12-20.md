# PierOps Fabric Monitoring R1.1 技术收尾验收报告

- 被验提交：`c53cc629e7477e1a66658be4dd0d6d5d108050c9`（分支 `feature/fabric-batch-inspection`；任务书提交 bd9aec1）
- 执行人：Muse；复核人：Codex（Leo 指定交复核）
- 授权范围：Leo 授权使用其测试机器、浏览器与 VPS 做隔离验收；2026-12-21 00:00（Asia/Taipei）Leo 在知悉运行时 execution-risk 提示后明确确认执行 c53cc62 代码跑 A 部分。隔离环境、独立测试 Hub、空库、测试 owner；不修改被验源码、不合并 main、不操作现网、不连接真实通知渠道、不外发。
- 起止时间（UTC）：2026-12-20T15:48Z（镜像构建）– 2026-12-20T16:58Z（E 清理完成）。浏览器对照 16:01–16:13Z；D 自然观察 16:14–16:30Z；A 测试 16:16–16:56Z。
- 结论：**除 D 第二轮 partial 外全部通过，不作无条件全通过。** D 的自然两轮调度证据成立（间隔、next、准时领取、归零、无第三轮），但第二轮采样覆盖 1/2，按任务书「partial 只能证明相应采样范围」，是否需补一轮完整采样由 Codex/Leo 判定。R1 遗留的 M07 有效采样对照已补齐（C1/C2 PASS）。

## 结果表

| 编号 | 状态 | 实际值、UTC 与脱敏证据索引 |
| --- | --- | --- |
| A1 双 UID | PASS | 普通账号 uid1000 与 uid65534 分别命中 `TestUnixSocketPeerCredTicketAndReplayProtection`，均 PASS、exit=0（16:31:29Z 起）。日志 `logs/A-helper-ordinary.log`、`logs/A-helper-65534.log` |
| A2 命令与 Provisioning | PASS | `TestRunTaskCommandMultilineUnix`、`TestRunTaskCommandEscapingAndWildcardsUnix` 实际通过 exit=0；`TestFormalHubAgentProvisioning` PASS 223.30s（rerun2）。日志 `logs/A-server-cmd.log`、`logs/A-test-rerun2.log` |
| A3 新增回归及常规检查 | PASS | fmt-check/protocol-check/check-public/vet exit=0；ui-check rerun exit=0，两条 sampled foreground patrol 用例 ok 19/ok 20；Hub `TestPatrolRevocationAndAtomicSnapshot` PASS 2.43s。日志 `logs/A-ui-check-rerun.log`、`logs/A-test-rerun2.log` |
| A4 双模块竞态检查 | PASS | 根目录 `make test-race` rerun2 exit=0（16:55:33–16:56:50Z，77s），Hub 35 包 + Agent 11 包（Makefile 列表）全部跑完，0 竞态报告；2 包无测试文件。日志 `logs/A-test-race-rerun2.log` |
| B 有效采样 | PASS | 默认镜像 `sha256:e067ec9f…`（真实前端、通知关闭），隔离 Hub 空库单调度、后台计划未启用、通知关；星型网络 r11-star 核心+边缘双成员、双边 Peer/握手正常，owner 手动核对保存预检快照 #1、revision=8、samples=2（15:54:04Z）。日志 `logs/B-instance.log`、`logs/B-sampling-gate.log` |
| C1 可见对照 | PASS | 5 分钟 2 轮、原标签页持续前台：首轮 16:01:54Z 保存快照 #2 samples 2/2，页面显示下一轮 16:06:54Z；第二轮 16:06:54Z 准时开始、16:07:00Z 保存快照 #3 samples 2/2。浏览器真实操作记录（父 agent 汇总） |
| C2 隐藏实验 | PASS | 全新同参数：首轮 16:07:20Z 保存快照 #4 samples 2/2，预定下轮 16:12:20Z；切到另一标签后 16:07:23Z 记录「巡检已停止」（visibilitychange 触发），约 10 秒返回不恢复；观察至预定第二轮 +60 秒后无第二轮、无新快照。浏览器真实操作记录（父 agent 汇总） |
| D 自然两轮 | 调度 PASS、第二轮 partial | 15 分钟 2 轮，页面关闭、只读观察、未手动触发。run#1 started 16:14:34.345Z、finished 16:14:34.800Z、completed、快照 #5 samples 2/2；next=finished 整秒+900s；run#2 started 16:29:34.346Z（不早于 next，延迟 <1s）、finished 16:29:34.380Z、**outcome=partial、快照 #6 samples 1/2**。其后观察 70s（>2 调度周期）：remaining/running/next/until 全归零、无第三轮、revision 未变（无网络写）、通知关、queued=0。日志 `logs/D-natural-two-rounds.log` |
| E 清理 | PASS | 清理前 API 核对：remaining=0、running=0、next=0、notices=false、queued=0，无在途任务。已删：隔离 Hub 容器与镜像（两机）、Quick Tunnel、TLS 代理、隔离 Agent/Helper 进程、pf9 接口、隔离目录、本地 owner 凭据与隔离根 CA。现网 pierops-agent 两机均 active，现网 Hub 未操作。文件柜中的凭据副本 1 天有效期、过期自清。2026-12-20T16:58Z 完成 |

## A 部分命令退出码

环境：x86_64、4 CPU、约 3.8GiB RAM、Docker golang:1.26（go1.26.12）、非 root tester uid1000（主目录存在可进入）、冷缓存首跑。日志 `logs/A-summary.log`。

| 命令 | 首跑 | rerun | rerun2（umask 022） |
| --- | --- | --- | --- |
| git rev-parse HEAD | 0 | — | — |
| git status --short | 0 | — | — |
| make fmt-check | 0 | — | — |
| make protocol-check | 0 | — | — |
| make check-public | 0（356s） | — | — |
| make ui-check | 2 | 0（补 nodejs、TMPDIR 归 tester） | — |
| make test | 2（390s，Hub 步骤失败阻断 Agent） | 2（743s） | **0（274s）** |
| make test-race | 2（87s） | 2（54s） | **0（77s）** |
| make vet | 0（55s） | — | — |
| Helper 双 UID | 0 / 0 | — | — |
| server 命令补证 | 0 | — | — |

首跑失败保留证据（`logs/A-test.log`、`logs/A-test-rerun.log`、`logs/A-test-race.log`、`logs/A-test-race-rerun.log`）：失败集中于 fence/identity 相关用例。根因为容器 umask 0002 使新建文件组可写、触发 fence 完整性检查拒绝；umask 022 对照下 make test 与 make test-race 全绿，非代码缺陷。check-public 首跑曾因 partial-clone 逐 blob 拉取中断，预取后重跑通过（`logs/A-firstrun-note.log`）。

## 跳过清单（5 项，均为条件跳过）

- `TestProvisioningSyntheticProfile`：需 PIEROPS_PERF=1 手动隔离 profile。
- `TestPostgreSQLIntegration` / `TestMySQLIntegration` / `TestMariaDBIntegration`：对应 DSN 未设置。
- `TestRestructureDump`：需 KOMARI_METRIC_RESTRUCTURE_DUMP 环境变量。

## 残留风险与待判定

1. **D 第二轮 partial（samples 1/2）**：观察期间执行端 VM 运行时重启导致 SSH 隧道中断（16:21Z 恢复只读观察，Hub 侧计划未受影响、未重新授权），spoke 采样缺失疑与隧道/Agent 连接中断有关。调度语义已证；完整采样覆盖未证。是否补一轮由 Codex/Leo 判定。
2. A 首跑 umask 0002 失败为环境因素，已对照实证；若生产/CI 环境 umask 非 022，fence 检查会同样拒绝，属预期 fail-closed 行为，记录备查。
3. 本报告未推送仓库，原始日志留受限目录 `logs/`（含未脱敏细节，不外发）。合并与上线由 Leo 另行决定。
