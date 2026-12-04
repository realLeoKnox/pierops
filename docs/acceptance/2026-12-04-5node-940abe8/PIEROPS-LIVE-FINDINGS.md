# PierOps 公网五节点实测 · 发现清单

基线：`940abe86d20fba731a46b6ecffc99e7b528ff2fb`。严重度为验收方评估。所有发现均有实机证据，未通过削弱安全校验的方式"修复"任何一项。

## F-FABRIC-02（中高）密钥轮换后 IPAM 公钥不更新，按文档流程无法恢复连接

- 现象：对 spoke 节点执行 rotate-key（confirm="ROTATE"）后，按 FABRIC.md §7 流程重新预览并 apply 计划，运行报告 committed，但核心节点 Peer 仍为旧公钥：轮换节点离线，且旧（可能已泄露的）公钥继续受信任。
- 证据：轮换后 Hub 当前 plan 中该节点 Peer 公钥仍为旧值；核心节点 helper committed 状态与实时 `wg show` 均为旧公钥；节点侧已是新公钥（旧钥备份 .key.prev 存在）；轮换时 network revision 亦未递增（与文档不符）。
- 影响：密钥轮换是节点密钥泄露时的标准恢复手段；当前实现下按文档操作会同时造成节点失联与旧钥残留信任。
- 恢复路径（实测有效）：对轮换节点重跑一次 keygen（返回 created:false 并把现有公钥登记回 IPAM），再重新 plan+apply，连接恢复。
- 建议：rotate-key 在同一事务内更新该节点全部分配的公钥并递增 revision；或在轮换响应中明确要求随后执行 keygen 并更新文档。

## F-FABRIC-03（中高）Fabric 成员/分配无删除路径，且无公钥的分配会阻断全网计划

- 现象：API 路由面无 DELETE member/allocation 接口。为负面测试创建的 IPAM 分配（节点未启用、无本地公钥）会进入此后全部计划预览并成为 blocker（"尚未生成本地 WireGuard 公钥"），任何 ACL/成员变更都无法再 apply。
- 证据：创建临时 iperf ACL 后 apply 返回 502 plan is not ready（指明该节点缺公钥）；该规则留在库中未生效。
- 影响：误分配、节点退役、失联节点撤权（FABRIC-SECURITY §6 建议的带外流程第一步就是"从成员列表移除"）在当前 API 上均无对应操作；一张残留分配即可冻结全网变更。
- 建议：提供带二次确认的成员/分配删除接口；或允许计划显式排除未就绪成员并明确标注风险。

## F-FABRIC-01（中）宿主 FORWARD 策略静默阻断 Fabric 核心转发

- 现象：星型网络 apply/commit 全部成功、握手正常、spoke↔hub 通，但 spoke↔spoke 经核心转发 100% 丢包。
- 证据：核心节点抓包可见去程包进入 pf0 但从不发出；对端 Peer 收发计数不变；宿主 `ip filter FORWARD` 策略为 DROP（Docker 设置），策略丢弃计数与测试包数吻合。临时插入一条 `-i pf0 -o pf0 -j ACCEPT` 后转发立即恢复（ping 0% 丢失、ACL 放行端口可达、未放行端口仍被 PierOps ACL 阻断），删除该规则后宿主防火墙恢复原状。
- 归因：PierOps 只管理自有 `inet pierops_fabric_<iface>` 表（设计上不动宿主防火墙），但未在 Stage 预检或文档中声明"核心节点宿主 FORWARD 链须放行 pf* 转发"这一前置条件；Docker 宿主机上必然踩中。
- 建议：Stage 阶段检测宿主 FORWARD 策略并明确告警；或在文档中列明核心节点前置条件。

## F-PROV-01（低-中）Provisioning 启用仪式对 Docker 部署摩擦大（安全姿态无损）

- 内容：启用需离线 pierops-config init。官方构建为 CGO 动态二进制，无法在 Hub 的精简镜像内运行（缺动态加载器），只能在宿主机以容器用户数值 uid 运行，并要求 /var/lib/docker 具备穿越权限；全部失败只返回同一句不透明错误（刻意设计），排障依赖 strace 与源码。本次共踩：构建链接方式、祖先目录组写位检查、DB 目录权限收紧、清单必须置于 0700 专属目录、Agent 清单同理等多处。
- 评价：每一步拒绝都是 fail-closed，未发现可绕过点；问题在可运维性。
- 建议：提供官方启用 runbook 与分项布尔自检输出（不泄密前提下指明失败类别）。

## F-FABRIC-04（低）Fabric status 端点仍返回 P7 时代 planned_state 文案

- 已加入 P9 网络的节点，GET /fabric/nodes/:uuid/status 仍显示 planned_state="unconfigured" 与"尚未启用声明式组网计划（P8/P9）"说明，与实际状态矛盾，易误导运维判断。另：非特权 Agent 的只读发现对 helper 已纳管接口返回 permission_denied（设计如此，文档有述），状态面无法反映 helper 侧真实接口状态。

## F-OPS-01（低）终端 MOTD 警告文案与实际权限不符

- Web 终端登录横幅称远程方（显示为 agent.leoknox.us）可"以 root 身份执行命令并修改文件"，但本部署中终端实际以受限 execution_user 运行，且该域名与本次 Hub 地址无关，属上游模板文案未随 fork 更新，易误导节点管理员。

## F-OPS-02（低）Hub 客户端基础信息未回填

- exec 任务结果中的 client_info（名称/CPU/系统等）为空，尽管 Agent 持续成功上报 Basic info；Hub 客户端行未见回填。不影响功能，影响资产信息完整性。

## 环境性观察（非产品缺陷）

- 漫游 CA 证书连接 mTLS 口时表现为连接挂起超时，而非立即 TLS 告警拒绝；最终仍被拒绝，无安全影响。
- Machine 02 → Hub 之间出现两次秒级网络抖动（No route to host / 连接超时），均自愈，记为环境网络问题。
- 节点时钟：Machine 03/04 本地时钟与 UTC 有约 5 小时标签偏差（时区配置），引用其日志时间戳时需注意；不影响协议时间校验（以 Hub 时间为准的环节均正常）。
