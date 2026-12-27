# 核心试运行前的本地候选验证

候选源码为 `0877e8b5203b896922ae36c63b7c4fea0683b1b1`，开发分支 `feature/fabric-batch-inspection`。验证日期为 2026-12-28。复核产物时使用此提交的独立检出，文档提交会改变 HEAD。没有上线、合并或发送通知。

## 复现与观察

首次在 7f38228 上执行 make test，Hub 出现 macOS 指标不支持、合法模块路径被拒两项失败，Make 在执行 Agent 前停止。修复后改用干净副本和 Go 1.26.12，保留原测试断言。宿主为 Darwin arm64，非 root，Node 26.3.0，npm 11.16.0，Python 3.15.3。以下为修复后的结果。

| 检查 | 结果与证据 |
|---|---|
| make test | 退出 0。Hub 55 个包、Agent 16 个包报告 ok。Hub 详细日志中 660 项顶层测试通过。未配置外部数据库、完整迁移样本或手动性能环境。Linux 专项另列 |
| make ui-check | 退出 0。Python 6 项、Node 36 项通过。CR-02 覆盖纳秒顺序、过期边界、跨年、非法输入。CR-01 覆盖成员不足、预览过期或不匹配、隐藏后迟到响应及撤权入口 |
| make fmt-check、make protocol-check、make vet | 均退出 0。含 Agent 的 Windows vet。另对变更的 Go 文件执行 gofmt |
| make check-public | 退出 0。候选非浅克隆可达 160 个提交，耗时 4.07 秒。仅说明本地可达范围 |
| make all | 退出 0。固定前端 0321789bc1989e53df729dfc98bed2a2800c39c6，经项目品牌脚本处理。五个 Darwin arm64 文件摘要复核通过，Hub 的 Go 构建信息显示候选提交且工作树干净。npm 报 glob 弃用和前端分块体积警告 |
| 真实前端归档复核 | zstd 完整性校验通过。在 hub 运行 go test -count=1 ./web/public ./web/router ./web/fabric ./internal/fabric ./pkg/jsruntime 退出 0。含 CR-01 准入、拓扑失效后停用和别名目录越界拒绝。默认 make test 使用占位主题，不能替代本项 |
| make agent-linux | 退出 0。两套 Linux 包分别通过外层 SHA256SUMS 和解压后包内 SHA256SUMS，未在目标节点安装 |

## 竞态与漏洞检查

- make test-race 退出 0，原范围 44 个包报告 ok。追加的 jsruntime 竞态检查暴露测试中异步日志的读写竞争。125566d 仅修改测试、Makefile 及记录。修复后两个相关用例在 -race 下各执行 20 次通过，扩展范围的 make test-race 退出 0，另跑该包普通测试、vet 和 make fmt-check 均通过。产物仍对应 0877e8b。
- make vuln 退出 0。两个 Go 模块的 govulncheck 均报告 No vulnerabilities found。范围不含 npm 依赖、容器基础层和线上配置。

## Hub 镜像

在新建的本地 Colima 虚拟机内执行 make hub-candidate。首次因客机缺少 DNS 解析文件，Dockerfile 语法镜像无法拉取。在客机 /run 临时补入 DHCP 提供的 DNS 后，重试退出 0。工具自测 3 项通过。默认关闭外发通知，镜像用户为 pierops。分别用 scripts/package-hub.py --verify 和 --agent 核对两套包，均通过。改用 --notifications 验证同一镜像时如预期拒绝。

- 镜像为 `pierops-hub:pilot-0877e8b5203b-1f3e921dc8bf`，仅 Linux arm64。
- 本地镜像 ID 为 `sha256:3470090c69e8fceaf4d1aaa8140271df020ef8fdc63a4b896c5e341bfa93fa17`。
- 导出 hub.tar.zst 的 SHA-256 为 `39f32a3777e702e877fbcf79ce92d3cc6d64baf190f8664e64caaf148c7e9b4a`。
- 离线核对导出镜像层摘要及 ELF 架构。Hub 为 Go 1.26.12、CGO 开启，文件 SHA-256 为 `07aa3d5cbdcfd3972daf63fad7961be51d68cba4f5d8fccd6f534fb5f0ce7cd0`。
- 未启动候选镜像。若目标 Hub 为 amd64，需在对应环境重新构建并核对，不能使用此 arm64 镜像。

## Linux 包摘要

以下按架构记录归档、Agent、Net-helper 的 SHA-256。摘要只对应本次产物，重打包时构建时间会改变。

- amd64
  - 归档 `4802286171068692035cdb57420c9d4a11a9946e20ae1ffb2073408856e89b37`
  - Agent `e3a87689d4e80c62721bc9357eb629689ea3d7230a1a64710efc57fb468453c6`
  - Net-helper `e061ca03a784ca2e5bb690dba82e8a86f7317bca4ee1f0962b457ddcfe324ca1`
- arm64
  - 归档 `5e9689780503047c20b104294594d0be5cf4a515d7f53fe5a5e180690f1f92b5`
  - Agent `ef281c2723e6acdf0c7780d0c8f9cadde80c5cfc493170c96ee2123f34398b03`
  - Net-helper `b7d6700a72f9991d1b111b831b41c8e1969a2a28d074829913efb6fd3b1b4c3e`

## Linux 独立进程验证

Go 1.26.12，Linux arm64，Alpine，非 root。使用候选提交的两模块源码、独立 vendor 依赖及占位主题。测试容器无外部网络、不映射宿主端口。运行命令为 `go test -race -timeout=11m -count=1 -v -run '^TestFormalHubAgentProvisioning$' ./internal/provisioninge2e`。该用例另行编译 Hub、Agent、配置工具，使用回环网络及临时身份，不验证上面导出的发布文件。

1. 与镜像构建并行时，7 秒上报出现 15.096 秒间隔，失败。单独重跑时，2 秒上报出现 4.018 秒间隔，失败。独立采样器每 100 毫秒比较墙钟增量和单调时钟增量，观察到约每 10 秒出现一对反向跳变，最大约 41.7 秒，最大调度间隔约 110 毫秒。
2. 仅在本轮新建的客机内暂停 systemd-timesyncd，保留 Lima 校时。未改测试、系统时间值或容差。复跑退出 0，用例耗时 201.51 秒，最大时钟跳变约 16 微秒。不能仅据这次通过将前两次失败完全归因于时钟。后续复验先检查时钟稳定性，若仍有间隔异常，保留逐条接收时间继续定位。不要据此关闭生产机校时服务。
3. 通过项包括实际证书续期、mTLS 同步、候选确认、基础信息刷新、重启恢复、断线、配置过期回落、跨密钥发布、两页恢复至修订 19 和以修订 20 回滚。每组采集四次真实上报，基础 7 秒、签名 2 秒、重启后 2 秒、过期后 7 秒的接收窗口分别约为 23.97、8.00、7.00、21.00 秒。结论限于用例允许的时间范围，不保证精确周期。

## 进入试运行前

按[核心试运行提案](CORE-PILOT.md)逐项取证。尚未执行远端 CI、三节点 netns、真实浏览器 C2、目标机器升级与备份还原、真实节点权限撤销或持续观察。先确定目标架构，再补齐同版构建、浏览器与隔离环境回退演练。未授权正式部署。
