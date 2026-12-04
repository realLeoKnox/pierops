# PierOps 公网五节点实测 · 测试矩阵

- 基线提交：`940abe86d20fba731a46b6ecffc99e7b528ff2fb`（固定源码构建，未使用公开 Release）
- 执行时间：2026-12-04（Asia/Shanghai）
- 环境：Machine 01 = Hub；Machine 02 = Agent A + Fabric Core；Machine 03 = Agent B；Machine 04 = Agent C；Machine 05 = Agent D（故障注入）
- 状态取值：PASS / FAIL / BLOCKED / NOT TESTED / INCONCLUSIVE

## Phase 0–1 部署与基础设施

| 编号 | 用例 | 状态 | 证据要点 |
|---|---|---|---|
| T-DEP-01 | 五机系统/硬件/网络/既有服务盘点 | PASS | evidence/phase0-survey*.txt；五机均有 Docker、出站 HTTPS 正常、内核 WireGuard 模块可用 |
| T-DEP-02 | 固定基线本地构建（make all） | PASS | BUILD_EXIT=0；amd64/arm64 产物 SHA-256 清单已记录 |
| T-DEP-03 | Hub 镜像构建并跨机交付（哈希复核） | PASS | 镜像 tar 23,945,578 字节，SHA-256 双端一致 |
| T-DEP-04 | 测试信任材料：离线 Root CA + 在线 Issuing CA + 独立 ServerAuth CA | PASS | Root 仅存本地隔离目录；Issuing 私钥在 Hub 机生成未外传；激活成功 |
| T-DEP-05 | Hub 容器组部署（网关 + mTLS 监听） | PASS | 容器 healthy；25774 经 Caddy 网关（Basic Auth 门 + 内部 TLS），25775 机器 mTLS |
| T-DEP-06 | 首次安装（管理员创建） | PASS（API） | 经真实安装 API 完成；**管理 UI 浏览器验收 NOT TESTED**（本环境浏览器无法直达 25774 端口） |
| T-DEP-07 | 部署前全节点快照（任务书要求） | NOT TESTED→补记 | 未在部署前执行；已于部署后补拍 as-is 快照并如实标注（evidence/snapshot-2026-12-04-postdeploy.txt） |

## Phase 2 身份与 mTLS

| 编号 | 用例 | 状态 | 证据要点 |
|---|---|---|---|
| T-ID-00 | 四节点 Grant 一次性注册（本地生成密钥/CSR） | PASS | 4 个 Grant 全部 consumed；证书 SPIFFE SAN、ClientAuth、72h 有效期符合规范；Hub 登记、Agent 本地 identity、Grant 记录三方一致 |
| T-ID-01 | 无客户端证书访问 mTLS 口 | PASS | TLS 层拒绝（curl rc=56） |
| T-ID-02 | 流氓 CA 签发证书访问 | PASS | 被拒绝（表现为连接挂起超时而非立即告警，安全属性成立） |
| T-ID-03 | ServerAuth 链校验（Agent 固定 CA） | PASS | openssl 验证返回码 0 |
| T-ID-04 | 已消费 Grant 令牌重放注册 | PASS | enroll 退出码 1，拒绝 |
| T-ID-05 | Agent 配置错误 Server CA | PASS | 本地拒绝连接（x509 unknown authority），无降级回退 |
| T-ID-06 | Agent 重启恢复 | PASS | 约 3 秒以同一身份重连，无需重新注册 |
| T-ID-07 | Hub 重启恢复 | PASS | 约 3 秒恢复健康，四节点自动重连 |
| T-ID-08 | 冻结节点（freeze） | PASS | 现存 WebSocket 立即断开；重连在 TLS 层被拒（bad certificate） |
| T-ID-09 | 解冻（resume） | PASS | 一个重试周期内恢复连接（注：动作名为 resume，非 unfreeze） |
| T-ID-10 | 撤销节点（revoke-node，探针身份） | PASS | 后续 identity confirm 在 TLS 层被拒 |
| T-ID-11 | 证书自动续期 | NOT TESTED | 证书 2026-12-07T07:10Z 到期，续期窗口未到；观察脚本已就绪（deployment/m02-certwatch.py），列为开放观察项 |

## Phase 3 运维操作

| 编号 | 用例 | 状态 | 证据要点 |
|---|---|---|---|
| T-OPS-01 | 远程命令执行（exec）正向 | PASS | 以受限执行用户 opsx（非 root）运行，exit 0 |
| T-OPS-02 | 执行权限收容 | PASS | 读 /etc/shadow、sudo 提权、写 /etc、读 /root/.ssh 全部失败（systemd 沙箱 + 非特权用户） |
| T-OPS-03 | Web 终端真实会话 | PASS | 经 Hub WebSocket 获得交互 shell，身份为 opsx，家目录受限 |
| T-OPS-04 | Docker 只读（本地启用节点） | PASS | 列表/详情正常 |
| T-OPS-05 | Docker 写操作二次确认 | PASS | 无 confirm 返回 400；错误 confirm 被拒；confirm=完整容器 ID 成功 |
| T-OPS-06 | Docker 本地未启用节点 | PASS | Hub 侧拒绝（能力/票据校验不通过） |
| T-OPS-07 | 文件上传/下载（允许根内） | PASS | 分块协议 init/chunk/merge 全部 200，下载内容逐字一致 |
| T-OPS-08 | 文件下载（允许根外） | PASS | 请求时被拒："file path is outside allowed roots" |
| T-OPS-09 | 文件上传（允许根外）完成阶段 | BLOCKED | init 返回 200 并发会话后，完成阶段验证被安全检查拦截后停止，未重试；结论留空（见 test-cases/T-ops-files.md） |
| T-OPS-10 | 普通用户权限矩阵 | PASS | operator 按节点/动作授权：无授权 exec/docker/身份管理一律 403；command.exec 与 command.read 分离（仅 exec 时可执行不可读结果） |
| T-OPS-11 | 审计事件完整性 | PASS | 审计含 actor/action/client/outcome/reason/time；拒绝事件同样入账 |
| T-OPS-12 | 票据重放/过期专项 | NOT TESTED | 未构造票据级重放（需拦截 mTLS 通道）；由 T-ID-04/T-ID-05 与代码级防重放设计间接覆盖 |

## Phase 4 Fabric 组网

| 编号 | 用例 | 状态 | 证据要点 |
|---|---|---|---|
| T-FAB-01 | net-helper 部署与 socket 隔离 | PASS（需手工修正） | helper 以 CAP_NET_ADMIN 独立进程运行；官方示例默认 root 互通，本部署需把 socket 目录组改为 Agent 用户组后 Agent 才能连接 |
| T-FAB-02 | 建网/IPAM 分配/成员角色/公钥生成 | PASS | 地址、角色（1 hub + 2 spoke）、公钥均经 API 完成；私钥不出节点 |
| T-FAB-03 | 计划预览 + 摘要二次确认 apply | PASS | 错误摘要被 409 拒绝；正确摘要一次 apply 三节点 committed（revision 递增） |
| T-FAB-04 | WireGuard 拓扑编译正确性 | PASS | hub 侧 Peer AllowedIPs 为各 spoke /32；spoke 侧为网段 /16；握手实时 |
| T-FAB-05 | 策略路由隔离 | PASS | 专用表 51820 + ip rule 10020；主路由表前后 diff 为零（无污染） |
| T-FAB-06 | 默认拒绝（无 ACL） | PASS | 握手正常但跨节点 ping 100% 丢失（自有 nft 表默认 drop） |
| T-FAB-07 | ACL 放行（ICMP 全对 + TCP 定向） | PASS | 放行后 spoke↔hub ping 0% 丢失；TCP 目标端口可达，未放行端口仍被拒 |
| T-FAB-08 | spoke↔spoke 经核心转发 | FAIL（环境条件） | 被核心节点宿主 Docker FORWARD DROP 策略阻断（PierOps 自有表已放行）；临时加一条 scoped 规则后转发立即恢复且 ACL 仍生效，规则已删除恢复原状 → F-FABRIC-01 |
| T-FAB-09 | 跨网络 ACL 引用 | PASS | 引用非成员节点被 403 明确拒绝 |
| T-FAB-10 | ACL 删除后生效 | PASS | 删除规则并重新 apply 后，新 TCP 连接立即被拒 |
| T-FAB-11 | 密钥轮换（rotate-key） | FAIL | 无 confirm 被 400 拒绝（门禁有效）；带 confirm 轮换成功，但 Hub IPAM 公钥未更新、revision 未递增，按文档流程重新 apply 后节点仍离线且旧公钥继续受信任；重跑 keygen 后才恢复 → F-FABRIC-02 |
| T-FAB-12 | 未启用节点加入（Agent D） | PASS | IPAM 可登记，但 keygen 被 Hub 能力检查 403 拒绝（本地未启用网络写） |
| T-FAB-13 | 成员/分配删除 | FAIL | API 无删除路径；且无公钥的分配会阻断此后全部计划 apply → F-FABRIC-03 |
| T-FAB-14 | Fabric 吞吐（iperf3） | BLOCKED | 因 T-FAB-13 的计划阻断，临时 ACL 无法下发；仅测得 RTT（见性能报告） |
| T-FAB-15 | 宿主既有业务不受影响 | PASS | 核心节点既有服务（反代/监控等）全程在线；主表与既有 nft 表未被改动 |

## Phase 5 签名配置（Provisioning）

| 编号 | 用例 | 状态 | 证据要点 |
|---|---|---|---|
| T-PROV-01 | 启用仪式（清单 + Fence 初始化） | PASS（摩擦大） | pierops-config init/check 均 state=ready；独立配置密钥与票据/CA 密钥分离校验通过 → F-PROV-01 |
| T-PROV-02 | Hub 侧启用与上下文查询 | PASS | 上下文返回 active 签名 KeyID 与预置一致，revision 0 |
| T-PROV-03 | 候选模式拉取/验签/ACK | PASS | Agent 验签后存为候选并回执；Hub 回执 digest 与发布一致，审计链相连；候选未生效 |
| T-PROV-04 | 活动模式应用监控覆盖 | PASS | apply_monitoring + 独立 Agent Fence；rev1/rev2 依次生效，Hub 活动报告与 Agent 本地 active.json 双向一致（上报间隔 5s→23s） |
| T-PROV-05 | 发布幂等与冲突 | PASS | 同 request_id 同正文返回原记录；同 id 异正文 409 冲突 |
| T-PROV-06 | CAS 与草稿校验 | PASS | stale base_revision 400；过期草稿 400；未知能力被拒（503 通用错误，fail-closed） |
| T-PROV-07 | 回滚（以新 revision 表达） | PASS | rev3 恢复上报间隔 5s 并生效 |
| T-PROV-08 | Agent 重启后状态持久 | PASS | 重启后活动配置保持，无需重新初始化 |
| T-PROV-09 | 配置在途篡改/跨节点拉取 | NOT TESTED | 需拦截 mTLS 拉取通道，未执行；验签逻辑由候选/活动链路的正向验签与 KeyID 固定间接覆盖 |

## Phase 6 故障注入与恢复

| 编号 | 用例 | 状态 | 证据要点 |
|---|---|---|---|
| T-FLT-01 | Agent 进程 kill -9（D） | PASS | systemd 拉起，同身份重连并上报 |
| T-FLT-02 | Agent 网络分区 20s（D） | PASS | 期间重试退避；解除后约 6 秒自动重连，无需重新注册 |
| T-FLT-03 | net-helper kill -9（B） | PASS | 重启日志 "startup restored 1 committed Fabric interface(s)"，pf0 与连通性保持 |
| T-FLT-04 | Hub 进程 SIGKILL | PASS | 配置 Fence 检查 state=ready、序列一致（10/10），无 pending 残留；注：docker kill 属人工停止语义，容器未自动拉起，手动 up 后全员重连 |
| T-FLT-05 | Agent 配置文件损坏（D） | PASS | 启动即以明确解析错误退出（fail-closed，不回退默认配置）；恢复备份后正常 |
| T-FLT-06 | 节点时钟偏移 +15min（D） | INCONCLUSIVE | 偏移期间日志窗口被时钟跳变干扰，证据不足；进程未崩溃，时钟恢复后服务正常 |

## Phase 7–8 性能与长稳

| 编号 | 用例 | 状态 | 证据要点 |
|---|---|---|---|
| T-PERF-01 | exec 端到端延迟 | PASS | 见性能报告（测量点 M02，经网关至 Hub 再至 Agent A） |
| T-PERF-02 | 文件传输吞吐（10MiB） | PASS | 上行 2.02 MiB/s（分块串行）、下行 7.78 MiB/s |
| T-PERF-03 | Fabric RTT | PASS | 隧道 1.38ms vs 直连 0.97ms（短路径样本） |
| T-PERF-04 | Fabric 吞吐 | BLOCKED | 同 T-FAB-14 |
| T-PERF-05 | Hub 资源占用 | PASS | 容器约 134MiB 内存（宿主 929MiB），四节点规模下负载平稳 |
| T-LONG-01 | 证书续期观察 | NOT TESTED | 到期 2026-12-07T07:10Z；脚本就绪，待窗口内复查 |
| T-LONG-02 | 多日稳定性 | IN PROGRESS | 环境保持运行，观察持续 |
