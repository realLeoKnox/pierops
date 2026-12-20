# PierOps Fabric Monitoring R1 验收报告

验收编号：FABRIC-MONITORING-R1 / 执行人：Muse（奶蛙）/ 复核人：待 Leo 指定 / UTC 窗口：2026-12-20 13:15–14:30 UTC（约）
代码 SHA：验收计划提交 `3fa36bc`（分支 `feature/fabric-batch-inspection`，未合 main）；被验代码固定提交 `12bd8a56dc29d9ede672fcd2c97e46a4b003d36a`（计划书指定，3fa36bc 与之仅差文档）
环境：本地隔离检出（x86_64，Go 1.26.0 / vuln 复跑 Go 1.27.5，Node v24.22.1，Python 3.12.3）；无 Docker；现网未操作（只读核查：Hub 仍为 `pierops-hub:18dac64` healthy，本轮代码未部署）
授权范围：Leo 2026-12-20 21:15 下达验收；按计划书隔离执行，不操作现网、不发真实通知、不合并 main。隔离接收器发送未获单独授权，未执行。

## 总体结论

**整轮不得写全通过。** Fabric Monitoring 相关逻辑在隔离测试层全部通过（internal/fabric、web/fabric、web/router 含巡检/通知/恢复用例，race 亦过），但计划书要求的真实浏览器（M07/M09/M13 浏览器部分）、真实进程中断重启（M10/M15 实机部分）、隔离接收器实收（M12 发送部分）、Docker 双镜像构建均未执行（BLOCKED/NOT TESTED，见下）。另有与本轮 Fabric 无关的基线失败 3 项（provisioninge2e 1 项、Agent 3 项中 2 项为环境、1 项需复核），照实记录。

## A 批次基线

| 命令 | 结果 | 证据 |
|---|---|---|
| make fmt-check | PASS（exit 0） | logs/A-fmt-check.log |
| make protocol-check | PASS（exit 0） | logs/A-protocol-check.log |
| make check-public | NOT TESTED（两次运行均 >10 分钟未完成终止：脚本对 144 个提交逐 blob 起子进程扫描，本机 CPU 限额下无法在合理窗口完成；未发现输出即不等于通过） | logs/A-check-public.log |
| make ui-check | PASS（30/30） | logs/A-ui-check.log |
| make test（Hub，非 root 重跑） | 657 PASS / 5 SKIP / 1 FAIL | logs/A-test-nobody.log |
| make test（Agent） | 3 FAIL（见下） | logs/A-test-agent.log |
| make test-race（Fabric 三包） | PASS（internal/fabric、web/fabric、web/router） | logs/A-race-fabric.log |
| make vet | PASS（exit 0，含 windows vet） | logs/A-vet.log |
| make vuln | Go 1.26.0 下 FAIL（标准库 42 项，修复于 1.26.1）；Go 1.27.5 复跑 PASS（Hub+Agent 均 No vulnerabilities） | logs/A-vuln.log |
| docker build ×2（默认/通知） | BLOCKED：验收机无 Docker | — |

说明：首次以 root 跑 make test 有 48 项权限类失败（Fence/密钥文件拒绝 root 与组可写祖先目录，属安全策略正确拒绝）；改以 nobody + 安全祖先目录重跑后仅剩 provisioninge2e 一项。SKIP 5 项：PostgreSQL/MySQL/MariaDB 集成、RestructureDump、ProvisioningSyntheticProfile（环境未备，非扩大跳过）。

基线失败明细（非 Fabric Monitoring 范围）：
1. `TestFormalHubAgentProvisioning`（provisioninge2e，480s）：末段 GET 本地 Hub 接口 connection refused。复现：nobody 下 `go test ./internal/provisioninge2e`。疑似长耗时下 Hub 进程提前退出，需 Codex 复核是否与 CPU 限额有关。
2. Agent `TestUnixSocketPeerCredTicketAndReplayProtection`：期望未授权 UID 被拒，实际先报 ticket already consumed。需复核断言顺序。
3. Agent `TestRunTaskCommandMultilineUnix` / `TestRunTaskCommandEscapingAndWildcardsUnix`：chdir /nonexistent，疑似 nobody HOME 环境问题，环境项。

## M01–M15 逐项

判定口径：隔离测试层证据完整记 PASS（标注层级）；计划书要求真实浏览器/实机/发送而未做的子项单独标 NOT TESTED/BLOCKED，不以测试替代。

| 用例 | 结果 | 证据（测试名，A-test-nobody.log） | 限制 |
|---|---|---|---|
| M01 权限与跨来源 | PASS（测试层） | TestFabricMonitoringAdminRoutes、TestFabricAutomationRequiresOwnerSessionEvenWithValidAPIKey | 真实账号/浏览器会话未测 |
| M02 纯配置与采样快照 | PASS（测试层） | TestSnapshotSampleScopesAndDuplicateMembers、TestInspectionTracksRemovalAndRejectsStale | 真实节点采样未测 |
| M03 混合无效引用整批拒绝 | PASS | TestMixedExpiredReferencesRejectWholeBatch、TestInspectionRejectsInvalidObservation | — |
| M04 告警证据/恢复/重入 | PASS（测试层） | TestAlertEvidenceOrderingAndAcknowledgement、TestAlertRejoinDoesNotReportRecovery | — |
| M05 确认 | PASS（测试层） | 同 M04 证据序与确认用例 | — |
| M06 留存 30 份 | PASS（测试层，含于 fabric 包全绿） | internal/fabric ok 83s | 未单独构造 >30 份手工场景 |
| M07 前台巡检切后台 | NOT TESTED | ui-check 30/30 仅脚本层 | 无真实浏览器，计划书明示脚本不能替代 |
| M08 2FA step-up 启停 | PASS（测试层） | TestPatrolActivationStepUpAndDisable（缺码/错码/正确码/停用）、API Key 混合会话 403 用例 | 真实浏览器未测 |
| M09 后台两轮/停用/降权/版本失效 | PASS（测试层）/ NOT TESTED（实机） | TestPatrolRevocationAndAtomicSnapshot（disable/demote/revision/success）、TestPatrolHasOnlyLiveScopedNetworkRead | 未做真实 15 分钟间隔两轮与关页面实机 |
| M10 中断恢复 | PASS（Store 层）/ NOT TESTED（真实进程） | TestPatrolRecoveryDoesNotDispatchExpiredWork | 未捕获真实领取窗口终止进程，计划书明示不得以预置库冒充 |
| M11 默认/通知构建渠道 | PASS（测试层）/ BLOCKED（镜像） | TestNoticeStatusDoesNotSeedGlobalSettings | Docker 双镜像未构建（无 Docker） |
| M12 通知投递 | PASS（替身层）/ NOT TESTED（实收） | TestNoticeTransitionsAndCancellation、TestNoticeAuthorizationRecheckedAtClaim、TestNoticeRecoveryPreview | 隔离接收器发送未获授权，未做 1/0/1 实收与非 2xx/超时实测 |
| M13 总览/导出交接 | PASS（测试层）/ NOT TESTED（浏览器） | TestOverviewKeepsEvidenceScopedAcrossNetworks、TestHandoffDoesNotEmbedStorageOrFreeText、TestFabricHandoffRequiresSuccessfulExportAudit | 慢响应切网等浏览器行为未测 |
| M14 审计失败回滚 | PASS | TestScheduledAuditFailureRollsBackAllEvidence、TestFabricHandoffRequiresSuccessfulExportAudit（503 无报告） | — |
| M15 暂停还原 | PASS（测试层）/ NOT TESTED（实机样本） | TestRestorePauseBlocksDispatchButAllowsRevocation、TestNoticeRecoveryPreview | 未用合成样本做暂停双读+真实重启全流程 |

## 证据分层

- source：计划书 FABRIC-MONITORING-R1.md（3fa36bc）+ FABRIC-MONITORING.md 判据；被验代码 12bd8a5。
- transcription：本报告数字均来自 logs/ 原始日志计数。
- calculation：PASS/FAIL/SKIP 为日志 grep 计数。
- real_world：仅现网只读版本核查一项（Hub 18dac64 healthy，未部署本轮代码）；其余均为隔离测试层，未冒充实机。

## 清理

隔离检出与工具链在本地验收目录，未触碰现网、未发送通知、未创建真实账号/渠道；无待清理的计划与队列。原始日志存受限目录，未提交公开仓库。

## 需复验范围

1. 真实浏览器：M07、M09 关页面、M13 切网/筛选/导出截图。
2. 真实进程中断：M10/M15 领取窗口终止 + 暂停重启 + 双读对照。
3. 隔离接收器（需 Leo 发送授权）：M12 的 1/0/1、非 2xx、超时 unknown。
4. Docker 双镜像构建与默认镜像未注册渠道核对（M11）。
5. 基线失败复核：provisioninge2e、Agent nethelper 断言顺序。
6. check-public 完整跑完（见 A 批次）。

## 补测（2026-12-20 22:19 Leo 补充授权后，UTC 14:25–15:04）

授权：可用测试机器实机测、隔离接收器实收、Docker 用 Build Machine 构建后传输（报告不写真实地址）。隔离原则不变：未操作现网 Hub/Agent，未发真实外部通知，未 push。

### 逐项状态变更

| 项 | 补测结果 | 证据 |
|---|---|---|
| Docker 双镜像 / M11 | PASS。Machine 03/04 前端构建 OOM（Node 堆上限），改 Build Machine 构建默认镜像（sha256:4a5bfaee…，92,576,647 B）与通知标签镜像（sha256:db680996…，92,632,980 B），产物传 Machine 03 三处 sha256 一致。默认镜像渠道列表为空、启用通知 409、策略未启用；通知镜像有 webhook 渠道但 URL 为空、全局 none、启用仍 409，不自动启用 | logs/B-docker-build.log、B-docker-run.log、B-docker-m03-oom.log、B-docker-m04-oom.log |
| check-public | PASS。Machine 03 隔离检出 179s 跑完 exit 0；本地超时系 CPU 限额下逐 blob 子进程吞吐不足 | logs/B-check-public.log |
| 基线失败 4 项 | 全部复核 PASS，均为环境因素：Agent 一项测试把未授权 UID 写死 65534=nobody UID（建议 Codex 改动态 UID），两项 nobody home=/nonexistent；Hub provisioninge2e 隔离重跑 223.13s PASS，A 轮 480s 为测试预算到期 | logs/B-baseline-agent.log、B-baseline-hub-provisioning.log |
| M09 后台巡检实机 | PASS（隔离实机，合成节点）。后台计划真实领取两轮（partial，快照 7/8）、停用后无新运行、版本改变后 run=stale、降权后 run=denied 且无快照；真实 15 分钟间隔自然两轮未等满（以受控领取验证），关页面部分待浏览器 | logs/B2-m09.log |
| M10 真实进程中断 | PASS。领取后 kill -9 隔离 Hub 并重启，租约到期后 run 记 interrupted、remaining 归零、无新快照、不重放；排队逾期计划 pending_closure=expired 后关闭 | logs/B2-m10.log |
| M12 隔离接收器实收 | PASS。Machine 03 本机接收器实收：异常 1、重复异常 0、恢复 1；接收器 500 → state=failed 不重放；慢响应超时 → state=unknown 不重放；正文无成员详情 | logs/B2-m12.log |
| M13 总览/导出 | PASS（API 层）/ NOT TESTED（浏览器切网）。导出 JSON 仅临时序号/UTC/计数/版本/有限状态，无网络名/UUID/CIDR/渠道/账号泄漏，生成审计存在 | logs/B2-m13.log |
| M15 暂停还原 | PASS（隔离实机合成样本）。暂停双读一致（pending_closure、待关闭原因不变）、后台不领取、停用可用、恢复后 sending→unknown、pending→cancelled、无重放 | logs/B2-m15.log |
| M07 前台切后台 / M09 关页面 / M13 浏览器切网 | NOT TESTED（待真实浏览器）。隔离实例保留在 Machine 03（127.0.0.1:18081，SSH 隧道访问，凭据文件本地 600），供浏览器验证后清理 | logs/B2-retained-instance.log |

### 补测后结论

**仍不得写全通过**，剩余未测仅真实浏览器三项（M07、M09 关页面、M13 切网/筛选）。其余上一轮 NOT TESTED/BLOCKED 均已补测通过，基线失败确认为环境因素。清理：构建机与 Machine 02/03/04 测试镜像/容器/卷/目录已删，既有 pierops-agent 均 active；隔离 Hub 实例保留待浏览器验证，验证后按 logs/B2-retained-instance.log 清理。

## 浏览器补测（2026-12-20 23:09 Leo 授权凭据自填，云浏览器真实操作隔离实例，owner 登录）

| 项 | 结果 | 证据 |
|---|---|---|
| M07 前台巡检切后台 | 行为与设计一致，完整验证受测试数据限制（部分通过）。页面文案明示切后台停止；b2-net-b 间隔 5 分钟共 2 轮启动后切走失焦，约 10 秒返回显示第 1/2 轮 23:27:09「无有效采样或引用不完整，未保存，巡检已停止」，无第 2 轮。但前台执行同样因无有效采样第 1 轮即停止，无法隔离「切后台」本身的影响；需有效采样网络才能完整验证 | 云浏览器操作记录 |
| M09 关页面后台独立 | PASS。b2-net-a 后台巡检启用 1 轮后关闭全部 Fabric UI 页，90 秒后重开新增记录 #8（23:28:16），计划回未启用，关页后 Hub 独立执行 | 云浏览器操作记录 |
| M13 总览/筛选/导出（浏览器） | 功能 PASS。总览筛选 2/2→1/2、搜索、网络切换同步、导出下载 786 bytes 成功；浏览器无法读下载文件逐栏核敏感性，但此前 API 层导出已验无敏感字段泄漏（B2-m13.log），合并判定 | 云浏览器操作记录 + logs/B2-m13.log |

### 最终结论

**除 M07 完整验证受测试数据无有效采样限制外，其余全部通过。** M07 观察到的行为（切后台后巡检停止、无第 2 轮）与设计一致，但因前台对照同样在第 1 轮停止，无法单独证明切后台的因果作用，该项标注部分通过、不写全通过；建议 Codex 在有有效采样节点的环境补一轮 M07 前台对照。M01–M06、M08–M15 均已通过（测试层/隔离实机/浏览器层证据见上），基线失败确认为环境因素，check-public 与 Docker 双镜像已补测通过。整轮结论：**有条件通过（M07 待有效采样环境复验）**。

清理（浏览器补测后）：Machine 03 隔离 Hub 实例与接收器已停止并删除目录，Quick Tunnel 已终止，本地 owner 凭据文件已删除；现网 pierops-agent active，现网 Hub 未操作。
