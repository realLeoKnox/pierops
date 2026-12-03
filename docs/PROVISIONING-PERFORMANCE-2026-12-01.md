# P10.5-F4 性能测量与最小优化 · 2026-12-01

## 方法与边界

本机：macOS 27.2 / Apple M3 / 24 GiB，Go 1.26.11 darwin/arm64，普通非 race Go 测试进程、SQLite WAL/FULL + APFS 临时私有目录。每场景新建数据库/Fence，无生产节点/凭据；并非 VPS 或容器容量保证。原 10×5、50×1 测量场景保留；本轮聚焦任务要求的五场景。完整本机规模测量 578.02 秒，包含发布/读取/ACK/活动审计、五轮空闲相同状态请求、恢复页和并发请求。

本报告的合成结果直接调用 **受保护 Store**，不是经过 mTLS/PKI/HTTP 限流的完整多节点 API 压测；不包含实际历史 CA/ServerAuth 用途清单读取成本。CPU 是该进程累计 CPU，RSS 是该进程生命周期累计峰值（多个子场景共享进程，不能解释为各节点增量）；主 workload 分配/CPU 在五轮空闲/恢复/并发前单独取样。签名验证的合成时钟固定以避免长规模运行越过样本有效期，真实到期行为另由正式进程测试观察。每场景历史包含三类审计，成本比单纯配置行数更高。1×1 只有一个发布样本，不是稳定 P95；没有置信区间或硬实时承诺。

复现（进入 Hub 模块，测试结果缓存禁用）：

```sh
PIEROPS_PERF=1 go test -count=1 -timeout 30m -run '^TestProvisioningSyntheticProfile$/(nodes-1-revisions-1|nodes-10-revisions-10|nodes-50-revisions-10|nodes-50-revisions-50|nodes-100-revisions-10)$' -v ./internal/provisioning
PIEROPS_PERF=1 go test -count=1 -run '^TestProvisioningSyntheticProfile/nodes-50-revisions-10$' -cpuprofile=/tmp/f4.cpu -memprofile=/tmp/f4.mem -v ./internal/provisioning
go tool pprof -top -alloc_space /tmp/f4.mem
```

## 定位和最小变更

50×10 优化前 CPU pprof：完整历史摘要路径累计采样 8.00 秒；GORM ScanRows 2.59 秒。内存 pprof 的 ORM Scan 与反射对象各占大量分配（Scan 约 2069.9 MiB、reflect.unsafe_New 约 896.5 MiB，样本包含空闲请求）。SQLite 字符串读取仍是必须付出的主要成本，不能靠缓存跳过外部状态检查。

唯一生产优化：在同一流式 SQL 查询内显式选择原有四类表的全部列，为每类行复用扫描目标，继续按原结构/顺序进行原样 canonical JSON + SHA-256；不为每一历史行重建 GORM 反射扫描上下文。没有进程结果缓存、没有 Merkle/新服务/新索引，没有略过外部 Fence 重读、完整历史/审计、签名/用途检查、CAS 或 WAL/FULL/原子提交。独立旧编码器对照测试证明摘要格式不变；原回滚/篡改/崩溃断言保留。非规范 NULL 等异常扫描仍拒绝，不采用默认跳过行。

| 50×10，单次相同 workload | 前 | 后 |
|---|---:|---:|
| 主操作分配 bytes | 5,939,173,720 | 3,565,265,784 |
| 主操作累计 CPU 秒 | 20.992 | 16.644 |
| 五轮相同状态 CPU 秒 | 12.645 | 8.494 |
| 读取 P95 ms | 8.220 | 6.143 |
| 发布 P95 ms | 28.043 | 25.891 |
| ACK P95 ms | 28.237 | 25.709 |
| 发布 P50 ms | 20.108 | 20.937 |
| 主 workload wall 秒 | 33.972 | 32.923 |
| 生命周期峰值 RSS bytes | 30,638,080 | 29,933,568 |

分配约降 40.0%、主 workload CPU 约降 20.7%；中位发布延迟没有改善，不能声称所有指标都变快。样本规模单次，主机背景负载/调度及文件系统会影响 wall/尾延迟。后续五场景是另一轮测量，不替代这组同 workload 前后对照。

## 五场景实测

P50/P95 单位 ms；CPU 单位秒；文件/RSS 单位 bytes。空闲为五轮每节点 Sync + 幂等 ACK + 相同活动报告（实际 Agent 已缓存成功 ACK 并限频心跳，不能把这个合成总量等同生产同步耗时）。全部场景相同状态审计增长 **0**。

| 节点×每节点版数 | 发布 P50 | 发布 P95 | 读取 P50 | 读取 P95 | ACK P50 | ACK P95 | 主 CPU | 空闲 CPU | DB+WAL 增长 | 累计峰值 RSS |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 1×1 | 18.220 | 18.220 | 0.745 | 0.745 | 11.236 | 11.236 | 0.009 | 0.010 | 115360 | 23330816 |
| 10×10 | 14.963 | 18.084 | 1.534 | 2.231 | 14.762 | 17.763 | 1.706 | 0.418 | 4163784 | 27426816 |
| 50×10 | 20.002 | 24.927 | 3.710 | 5.749 | 19.934 | 24.526 | 15.687 | 8.494 | 4898232 | 30638080 |
| 50×50 | 44.832 | 72.829 | 15.757 | 28.958 | 44.340 | 71.960 | 305.091 | 44.538 | 10870200 | 36241408 |
| 100×10 | 24.032 | 35.060 | 6.136 | 11.543 | 24.403 | 35.420 | 53.364 | 33.319 | 5754528 | 36241408 |

恢复为某一真实 Store 节点从 revision 1 至固定头的完整分页，仍逐条原签名/历史/摘要；这里不是网络耗时，也不是正式 Agent 完整恢复时间。并发 8 workers×5 次 Current，共 40 请求；同一 Store 的 Fence 串行检查和真实 SQLite 查询保留。

| 场景 | 恢复页数 | Store 恢复秒 | 并发请求数 | 失败数 | 并发 wall 秒 |
|---|---:|---:|---:|---:|---:|
| 1×1 | 0 | 0.000000 | 40 | 0 | 0.012 |
| 10×10 | 1 | 0.001945 | 40 | 0 | 0.089 |
| 50×10 | 1 | 0.006629 | 40 | 0 | 0.388 |
| 50×50 | 4 | 0.128978 | 40 | 0 | 1.898 |
| 100×10 | 1 | 0.020204 | 40 | 0 | 0.858 |

原始记录：[前](measurements/provisioning-f4-before-2026-12-01.txt)、[后](measurements/provisioning-f4-after-2026-12-01.txt)、[全部场景](measurements/provisioning-f4-scales-2026-12-01.txt)。私有临时数据库、私钥、配置、二进制及 pprof 文件没有提交。

## 正式 Release Agent 比较

新增手动 GitHub Actions `Provisioning release profile`，在隔离 Linux 上沿用**完整正式程序验收及断言**，仅把构建切换为非 race、trimpath/stripped、Agent CGO_ENABLED=0 的发布方式。按 default_disabled、candidate_sync_retained_overlay_disabled、active_normal_sync、hub_unreachable 各 10 秒和 long_idle_normal_sync 60 秒取本进程 CPU/RSS；统一 2 秒 settle，200ms 采样 RSS。普通监控始终开启，不把 Agent 总 CPU 全归因配置同步。候选对照明确保留先前活动证据但本次进程未 opt-in，报告 apply_disabled 并使用基础参数。

最终采用 [正式 Release 运行3](https://github.com/realLeoKnox/pierops/actions/runs/46575120289)，实际完整进程验收361.98秒通过（含A撤销/B退役/C签发、两页恢复、新revision回退）。环境为Ubuntu24.04 hosted runner / Go1.26.11 linux/amd64 / Linux7.0.0-1020-azure x86_64 / 4个online CPU，CPU型号未记录。源码371f6bb的Agent目录与最终1ed3733字节一致；后两次提交只改Hub预演已知状态绑定及用例等待新报告。实际普通race CI另行核验最终Hub，不能把本测量当作额外Hub改动的替代验证。

| 正式Agent模式 | wall秒 | 本进程CPU秒 | 末次RSS KiB | 200ms采样峰值RSS KiB |
|---|---:|---:|---:|---:|
| 默认关闭 | 10.025 | 0.010 | 14688 | 14688 |
| 候选同步（保留旧overlay但本进程不应用） | 10.025 | 0.020 | 13852 | 14120 |
| 活动参数与正常同步 | 10.024 | 0.040 | 16252 | 16252 |
| Hub暂不可达 | 10.024 | 0.000 | 17196 | 17196 |
| 较长空闲/正常同步 | 60.143 | 0.180 | 17196 | 17724 |

这是同一隔离运行中的实际进程总量，包含普通监控、不同报告间隔和基础信息刷新；不能推断为配置功能净增CPU/RSS或证明断网CPU为零。CPU以实际CLK_TCK计数采样、存在时钟量化，10秒窗口很短；RSS峰值为200ms离散样本，可能漏瞬态，不是VmHWM。统一2秒settle尽量排除启动，不承诺长期稳态/公网/生产性能。原始 [Release记录](measurements/provisioning-release-f5-2026-12-01.txt) 保留真实时窗和模式。

[前置运行2](https://github.com/realLeoKnox/pierops/actions/runs/46573301165) 亦通过359.83秒；运行1的非规范候选清单失败已修正，不作通过证据。不使用原race进程约54MiB的RSS替代以上非race数据。

## 建议与限制

5–50 节点可保留现有安全结构。较长历史下宜从 60–120 秒同步周期起步（支持范围 2–300 秒），结合真实部署观察 CPU、请求排队及 UI 延迟；50×50 的读取 P95 28.958ms、相同状态合成 CPU 44.538 秒/五轮显示完整历史仍会线性增长，不能无限缩短周期或承诺大型集群容量。性能问题记录为后续容量提案，不引入第二套分布式体系。恢复预算仍固定，不因性能调整跳过原始证据或降低水位。

2026-12-03 交接核验：最终Hub代码1ed3733的[CI #77](https://github.com/realLeoKnox/pierops/actions/runs/46575820370)四项通过，正式进程282.05秒，包含机器自报依据变化拒绝。以上12月1日Release/合成测量为当时原始结果，未改写成12月3日重新测量，也不代表真实VPS。
