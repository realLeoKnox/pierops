# RC1 核心链路审查 · 2026-12-28

**结论**　进入隔离验收准备阶段。接入、运维、回执和恢复均有实现，现场闭环尚缺本版的浏览器、真实节点及恢复证据。未批准上线。RC1 是本轮稳定化阶段的名称，与旧版 v0.10.0-rc1 标签分开。

开发分支 `feature/fabric-batch-inspection`，审查起点 7622736，运行代码及产物基线 `929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd`。本轮检查关键调用关系、失败处理和可重复回归，未穷举所有上游插件、数据库后端或网络拓扑。实机执行见 [Muse 任务书](RC1-MUSE.md)。

## 已修复的断点

| 提交 | 问题与处理 | 可重复证据 |
|---|---|---|
| 795af31 | 终端录制无法打开仍可转发，写入或同步错误也可能显示完成。现在启动失败关闭匹配的连接对，事件写入失败终止转发，文件故障尝试标为 failed | [回环连接](../../hub/web/api/terminal/forward_test.go)、[故障注入](../../hub/internal/audit/audit_test.go) |
| 72d2c5e | 文件缺结果审计，Docker 和 Fabric 会把原始错误写入审计，旧文件日志含路径。统一按许可操作名记录回执，分离请求取消、撤权、超时、无效答复及明确失败 | [八组转发用例](../../hub/web/agent/relay_test.go)、[结果语义](../ACCESS.md) |
| 5c27b02 | 旧节点返回的列表、预览、任务或容器结果可能覆盖当前选择，目录读取误带验证码。切换时失效旧请求，提交即清空验证码，防止等待中的重复点击，检查 Docker 回执及命令结果权限 | [六组模拟交互](../../scripts/test-ops.mjs)，真实浏览器另验 |
| 929e07d | 重复节点、任务与结果分开落库、重复回执覆盖历史。授权前拒绝重复目标，事务创建任务和待处理结果，首份完成结果不可覆盖。相同内容和退出码可重确认，保留原时间，歧义行回滚 | [任务事务](../../hub/database/tasks/tasks_test.go)、[权限预检](../../hub/internal/access/access_test.go) |

## 端到端核对

| 链路 | 源码与本地可验证部分 | 尚未闭合的现场证据 |
|---|---|---|
| 首次接入、迁移和续期 | [Enrollment](../../hub/internal/enrollment/) 签发登记及挑战恢复 → [机器入口](../../hub/web/machine/router.go) 确认与续期 → [身份状态](../../hub/internal/machine/) 核对凭据、模式与独立水位。Agent 使用[独立 transport](../../agent/internal/mtlstransport/) | R1、R6 真实证书切换、旧身份失效、网络入口隔离与重连 |
| 身份变更与撤权 | [启动接线](../../hub/internal/server/bootstrap.go) 将身份变化接到连接清理及能力重置。无保留序列号时关闭终端、中断文件传输，唤醒文件、Docker 和 Fabric 等待者。续期保留新序列号与整节点撤销条件不同 | R2–R6 在途操作、已打开会话的停止时间和目标端实际副作用 |
| 授权与执行 | [RPC 权限范围](../../hub/internal/access/rpc.go) → [命令创建](../../hub/web/rpc/jsonrpc/admin.system.go) → [签名派发](../../hub/web/agent/operations.go) → [Agent 收票](../../agent/server/websocket.go) 和[本地策略](../../agent/internal/localpolicy/) → [认证节点回执](../../hub/web/api/client/report_v2.go) | R2 真实执行身份、退出码、越权对照。任务落库和远端执行跨进程，掉线后未收回执须人工确认，不承诺恰好执行一次 |
| 终端、文件、容器 | [终端转发](../../hub/web/api/terminal/forward.go) 与录制、[传输管理](../../hub/web/filemanager/)、[Docker 适配器](../../agent/internal/docker/)、[请求结果](../../hub/web/agent/relay.go) 均有独立测试 | R3–R5 回放、实传文件摘要、实际容器状态。操作成功答复不能证明最终状态。数据库故障可能导致结果审计缺失 |
| 配置下发 | [签名与发布](../../hub/internal/provisioning/) → [本地持久化](../../agent/internal/provisioning/) → [实际周期](../../agent/server/monitoring_schedule.go)。[历史 Linux 测试](2026-12-28-CORE-LOCAL.md)仅覆盖 0877e8b | R6 当前版 Linux 正式进程用例及节点端的续期、重启、断网、过期、回退实际时间线 |
| Fabric | [巡检及快照](../../hub/internal/fabric/) → [受限派发](../../hub/web/agent/operations.go) → [Helper](../../agent/internal/nethelper/)。覆盖未就绪拒绝、拓扑丢失后停用、摘要精度与模拟隐藏页面 | R7 三节点内核、浏览器与代理计数。旧 C2 仅覆盖 c53cc62。计划状态、实际观测与真实转发分别验收 |
| 恢复和持续运行 | [恢复指引](../OPERATIONS.md) 已更正只回退数据卷和票据私钥就能恢复的旧说法。代码检查覆盖身份水位和旧快照拒绝 | R0、R8、R9 同版镜像、兼容回退、独立救援、逐机清理和持续观察 |

## 构建与回归证据

环境为 Darwin arm64，Go 1.26.12，Hub 与 Agent 分别使用 GOWORK=off。主工作树的本地 AGENTS.md 变更未进入构建。929e07d 提交后 e45d0b3 只改了两个运行时测试文件及开发记录。用独立 929e07d 检出加上逐文件比对过的测试补丁完成复测，保留原超时和安全断言。

- 首轮同时执行编译、测试与静态分析时，Agent 的 TestVerifiedTransportForHTTPAndWSS 在 3 秒内未连上回环地址；竞态检查另有 TestChildProcessOutputLimitAndExitCode 超时及 TestAbortControllerCancelsFetch 未观察到服务端取消。首次失败保留，不能据并行负载直接判定网络问题根因。
- 测试修复将 fetch 取消与服务端收到请求对齐，测试辅助子进程仅省去竞态运行库额外的退出等待。两项 -race 各 10 次通过，未改动的 mTLS 用例 -race 5 次通过。随后按目标串行复跑，限制包并发为 3。
- make test 退出 0，Hub 56 个包、Agent 16 个包报告 ok。Hub 665 项顶层用例通过。Linux 进程验收、手动性能采样、外部 PostgreSQL、MySQL、MariaDB 及完整迁移样本未覆盖。Agent 默认关闭的联网测试仍未启用。
- make test-race 退出 0，46 个包报告 ok，含新增的终端包。make vet、make fmt-check、make protocol-check、make ui-check 均退出 0。前端模拟及离线测试共 48 项通过，其中 Node 42 项、Python 6 项。未验证真实浏览器。
- 929e07d 的 make vuln 在两个 Go 模块均未报告已知可达漏洞。make check-public 通过。镜像工具模拟测试 3 项通过。没有执行远端 CI 或部署。
- make all 通过，实际前端基于 0321789bc1989e53df729dfc98bed2a2800c39c6，打包后通过 zstd 检查。真实主题下 router、api/terminal、public、agent、database/tasks、internal/access 六包复验通过。保留前端依赖弃用和分块体积警告。未执行 npm 依赖漏洞审计。
- make agent-linux 通过，两个架构的归档及各自包内 SHA256SUMS 复核通过。以下摘要限本轮本地产物，不是发布签名。没有构建或启动同版 Docker Hub 镜像，旧镜像不可替代 R0。

| Linux Agent 与 Helper 归档 | SHA-256 |
|---|---|
| pierops-acceptance-929e07dd7f93-linux-amd64.tar.gz | `a41f87d1a69e4d955b5873be3604af699a805061c8376782cc1993ddb06de5e5` |
| pierops-acceptance-929e07dd7f93-linux-arm64.tar.gz | `43355df12f9cf8c09a8b3d5a4042032f6ce9b39175d1c233a5a0282479d94de4` |

<a id="linux-rc1"></a>

## 2026-12-28 · 同版 Linux 本地补验

本节补充上文最初未执行的 Linux 项。使用 929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd 独立检出，临时 Colima Linux arm64 虚拟机，未挂载宿主目录。无目标机器接入。现场各项仍按 [Muse 任务书](RC1-MUSE.md)独立判定。

### R0 构建与交付

- 客机解析文件缺失，按客机 DHCP 临时补齐。Docker 初始化中断过一次构建，待就绪后重跑原版 `make hub-candidate` 通过。固定前端 0321789bc1989e53df729dfc98bed2a2800c39c6，保留上游 npm 弃用警告。未启动 Hub 镜像。
- `scripts/package-hub.py --verify` 分别与 amd64、arm64 Agent 清单比对通过，包内文件摘要通过。镜像用户 pierops，通知关闭。追加 `--notifications` 后明确拒绝。清单匹配只证明版本元数据，不证明跨架构运行。
- 本地目录 `bin/rc1-929e07dd7f93/hub-linux-arm64/`。归档和清单不进 Git。对照下表后仍须核对实际接收的文件及可信来源。重新构建可能产生其他摘要，须另存本次记录。

| 对象 | SHA-256 |
|---|---|
| hub-linux-arm64.tar | `0157aafc7d62fde8846eac4870299ba5e3c971582517f980b1bc9ed18735b066` |
| BUILD.json | `331086dacfb7d091ff6b520c67cc04f3eb7e28415aa6e4d8291b7f6e4e4eb30e` |
| 本机 Docker 镜像 ID（OCI 索引） | `02e6f6707c05f07d4fec78ac43a3125d825786687081d2185e611877555f4420` |
| linux/arm64 配置 | `05a2e097a91c3bff4887c1a25323822213927479511a36488b9596a9ec3e5b83` |

初次直接拿配置摘要对比镜像 ID 不相等。复核归档 index.json 的顶层引用与 BUILD.json 一致。沿该引用逐级重算索引、linux/arm64 清单、配置和五层内容的摘要及长度，复查配置中的用户、提交和通知标签，均符合。没有修改校验器或重写清单。

### R7 三节点回归

Go 1.26.12，断网测试容器内执行 `sh scripts/test-fabric-netns.sh`。首次创建 netns 遭拒，第二次设置 pf0 转发因只读挂载失败并报告回滚。仅本轮临时测试容器使用 NET_ADMIN、SYS_ADMIN 和针对 AppArmor、systempaths 的放宽，无宿主挂载、端口映射或外部连接。此权限组合不适用于部署。原用例 TestLinuxNetnsThreeNodeStarFabric 明确 PASS（21.38 秒），覆盖 TCP、UDP、ACL 撤回及重新授权、Peer 撤权、轮换与崩溃超时回滚。未覆盖真实宿主转发策略、实际节点或 C2 浏览器行为。

### R6 正式进程回归

Go 1.26.12，Linux arm64 Alpine，使用同一检出的双模块 vendor 依赖和占位主题。镜像构建结束后以 UID 10001 在断网容器运行任务书中的 TestFormalHubAgentProvisioning，保留竞态检测、原断言和超时。明确 PASS，耗时 221.02 秒。测试自行编译 Hub、Agent 和配置工具，仅使用回环与临时身份。此项不覆盖导出镜像或交付包的启动。

| 阶段 | 目标间隔（秒） | 实际收到 4 次上报的首末跨度（秒） |
|---|---:|---:|
| 本地基线 | 7 | 22.976 |
| 签名配置 | 2 | 9.001 |
| 重启恢复 | 2 | 7.007 |
| 第二次签名配置 | 4 | 13.001 |
| 过期恢复本地值 | 7 | 22.998 |
| 以新修订回退 | 2 | 8.006 |

基础信息刷新间隔 61.017 秒，空闲观察 10.012 秒内配置活动审计增量为零。接收跨度含调度和传输延迟，不作为生产性能承诺。临时虚拟机及测试盘已清理，原 Docker 上下文和两个已停止的环境保持原状。下一步为获准后的隔离实机验收，尚未执行部署、外发、远端 CI 或合并。
