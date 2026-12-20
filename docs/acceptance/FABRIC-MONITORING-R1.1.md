# PierOps Fabric R1.1 复验任务书 · Muse

**状态为待执行。** 请在 Leo 授权的隔离环境完成本轮复验，交付脱敏报告。执行人 Muse，复核人由 Leo 指定。以这份任务书为执行范围，参考 [R1 报告](PIEROPS-FABRIC-MONITORING-R1-2026-12-20.md) 和 [原始判据](FABRIC-MONITORING.md)。无需重做全部 M01–M15。

- 开发分支 `feature/fabric-batch-inspection`，固定被验提交 `c53cc629e7477e1a66658be4dd0d6d5d108050c9`。任务书在后续文档提交中。新建干净检出，记录完整 SHA 和工作树状态。与 R1 的 `12bd8a5` 相比，仅测试与文档变化，不混用其他版本产物。
- 本轮须补齐 **UID 65534 下的拒绝路径、非 root 测试环境、完整 make test-race、M07 可见性对照、M09 自然两轮**。预留至少 35 分钟实际观察时间，另计构建、测试和清理。
- R1 临时实例已清理。使用独立测试 Hub、空库、隔离节点和测试 owner。权限不足即标 BLOCKED。不得操作现网、连接真实通知渠道、外发消息、改主机账号或安全策略、触发远端 CI、修改被验代码或合并 main。不得通过修改数据库、调系统时间、缩短间隔、强制领取或跳过用例获取通过结果。

## A · 开发侧回归与完整竞态检查

在 Linux 运行，记录架构、工具链、可用 CPU/内存、构建缓存冷暖和各命令退出码。测试账户须非 root，系统账号数据库中的主目录存在且可进入。仅设置 HOME 无法修复 /nonexistent。临时目录及缓存归运行账号所有，并满足项目权限检查。不要输出账号详情或凭据。

1. 普通非 root 账号，在仓库根目录逐条执行下列命令。保留失败首跑和重跑证据。make test 的 Hub 步骤失败会阻断 Agent，须分开标注。检查 Provisioning 三次构建耗时、总耗时及上下文状态，不能仅凭连接拒绝推断超时。

```sh
git rev-parse HEAD
git status --short
make fmt-check
make protocol-check
make check-public
make ui-check
make test
make test-race
make vet
```

2. 在上述普通账号及另一独立的 **UID 65534** 测试环境分别执行同一条命令。后者只需运行该项。用已有隔离运行器，确保可读检出、可写 Go 缓存与临时目录。无此条件时只标该项 BLOCKED，不为验收调整宿主账号。

```sh
id -u
(cd agent && GOWORK=off go test -count=1 -v ./internal/nethelper -run '^TestUnixSocketPeerCredTicketAndReplayProtection$')
```

3. 核对以下结果。只有命中目标用例且未跳过才可通过。Agent 默认摘要不显示逐项执行，可用以下命令补证。

```sh
(cd agent && GOWORK=off go test -count=1 -v ./server -run '^TestRunTaskCommand(MultilineUnix|EscapingAndWildcardsUnix)$')
```

| 编号 | 必须取得的证据 |
|---|---|
| A1 | 两种 UID 均命中 Helper 测试。合法请求、重放、未签名和未授权身份四项断言均通过，未授权路径不能落到票据已消费 |
| A2 | 普通账号两个命令用例及 TestFormalHubAgentProvisioning 实际通过。记录测试预算和退出情况 |
| A3 | make ui-check 中两条 sampled foreground patrol 用例通过，Hub 的 TestPatrolRevocationAndAtomicSnapshot/success 通过 |
| A4 | 根目录 make test-race 完整结束，Hub 与 Agent 的 Makefile 列表均跑完，无竞态报告。仅三个 Fabric 包或仅一端通过均不够，逐项说明跳过及原因 |

## B · 实机准备与采样门槛

1. 使用固定提交构建默认 Hub 镜像，记录镜像 ID、隔离 Agent 和 Helper 版本、浏览器版本与 UTC 时间。首次启动设置 `PIEROPS_FABRIC_PAUSED=true`，隔离外部出口，检查无残留计划和队列，保持通知关闭。仅运行一个调度实例。
2. 使用已有授权的测试星型网络，至少一个核心和一个边缘成员，具备有效的受管接口和预期 Peer。先以测试 owner 手动批量核对并附采样保存。确认至少一条有效采样引用、保存成功、快照 samples > 0，记录初始 revision 和快照编号。若无法有效采样，停止 B 后续相关项，报告具体原因。不要用空引用、纯配置快照或伪造响应替代。
3. M07 期间保持 Hub 后台计划未启用。各组使用同一网络、账号和版本。单独记录手动预检快照，按新增编号和 UTC 分组，避免历史留存上限导致误判。预检后不再人工保存。只保留脱敏计数，不留采样引用原值。

## C · M07 真实浏览器对照

两组都选页面巡检 **5 分钟、2 轮**。必须先看到首轮快照保存成功、采样大于零，且页面明确显示下一轮时间。第一轮因采样失败停止时不能判定切后台有效。

| 组别 | 操作 | 通过标准 |
|---|---|---|
| C1 持续可见 | 保持原标签页前台，不锁屏、不切网络、不手动刷新，等待自然完成 | 两轮各产生一份不同的有效采样快照。第二轮在第一轮保存与刷新完成后等待五分钟才开始 |
| C2 隐藏后返回 | 全新启动同参数计划。首轮成功并排期后切换到另一标签，确认原页发生 visibilitychange 且 document.hidden 为真。约 10 秒后返回，保留原页直到预定第二轮时刻再过 60 秒 | 返回时已停止，不自动恢复。只有第一轮快照，第二轮无核对请求、无保存请求 |

记录两组的首轮保存、预定下轮、隐藏与返回、实际第二轮或观察截止时间，附页面状态与请求计数。只失去焦点不能证明页面隐藏。C1 不成立时 C2 的因果结论保持未决。若出现隐藏后再次派发，保留证据并停止该项。

## D · M09 Hub 自然两轮

1. 停止前台巡检，确认无其他计划。仅在已授权的隔离环境解除后台暂停并重建 Hub，核对暂停标记已清除，通知仍关闭。使用同一有效采样网络，启用 **间隔 15 分钟、2 轮** 的 Hub 后台计划。记录授权与关闭全部 Fabric 页面时间。
2. 用独立只读观察端核对 `GET /api/admin/fabric/networks/:id/patrol` 和同网络的 `GET /api/admin/fabric/networks/:id/snapshots`。第一轮完成后记下 finished、remaining=1、running=0 及 next。保持页面关闭，等待自然调度，不调用手动巡检接口。
3. 比对 UTC 秒级时间。next 应约为第一轮完成后 900 秒，按整数 Unix 秒比较。第二轮 started 不早于 next。Hub 每 30 秒检查到期任务，记录实际延迟。超出两个调度周期还未领取时先记录进程、暂停状态和负载，再查明原因，不补触发。
4. 第二轮完成后再观察至少两个调度周期。重新打开页面核对总计两个不同运行编号、两份关联快照、采样数均大于零，remaining、running、next 和 until 均归零，无第三轮，无网络写操作。分别列出 completed 或 partial 及覆盖数。partial 只能证明相应采样范围。未自然等满、只有单轮或运行期间重新授权均不能通过 D。

## E · 停止、清理与交付

出现越权、非预期写入、重复派发、外发或隔离失效时立即停止相关操作，隔离出口并保留最少脱敏证据。结束后停止前台巡检、停用剩余后台计划，核对无在途任务、无通知队列，撤销临时授权，清理本轮创建的容器、卷、访问通道及凭据。不得清理共享资源。

交付一份 `PIEROPS-FABRIC-MONITORING-R1.1-YYYY-MM-DD.md` 给 Leo。保留 R1 原报告。未经单独授权不推送原始材料，日志、截图留受限目录，屏蔽 Cookie、OTP、地址、节点身份、密钥及完整请求体。

| 编号 | 状态 | 实际值、UTC 与脱敏证据索引 |
|---|---|---|
| A1 双 UID | NOT TESTED | |
| A2 命令与 Provisioning | NOT TESTED | |
| A3 新增回归及常规检查 | NOT TESTED | |
| A4 双模块竞态检查 | NOT TESTED | |
| B 有效采样 | NOT TESTED | |
| C1 可见对照 | NOT TESTED | |
| C2 隐藏实验 | NOT TESTED | |
| D 自然两轮 | NOT TESTED | |
| E 清理 | NOT TESTED | |

报告附 SHA、版本、授权范围、执行人、复核人、起止时间、每条命令退出码、跳过清单及残留风险。实测不符记 FAIL，缺必要条件记 BLOCKED，未执行记 NOT TESTED。全部必验项证据齐备且清理完成后方可建议关闭 R1.1。合并与上线由 Leo 另行决定。
