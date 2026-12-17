# 五节点发现修复与下一轮验收指南

日期：2026-12-04（UTC+8）。原始实测基线 `940abe8`，报告归档 `88275c2`。本文对应后续修复提交；验收时记录实际 `git rev-parse HEAD`、Hub 镜像 ID、Agent/Helper SHA-256，不以文件日期代替版本。原报告保留不改写。本指南是复验要求，**不是新版本已经完成实机验收的声明**。

## 修复对应表

| 发现 | 本轮处理 | 必须补验 |
| --- | --- | --- |
| F-FABRIC-02 | keygen/rotate-key 按节点与接口解析实际成员；省略 network_id 仍登记关联公钥并递增 revision；错误显式网络在派发前拒绝；登记失败不返回成功；同钥 keygen 不重复递增 | 换钥后核对数据库、预览、所有存活 Peer 的真实公钥；旧钥必须消失 |
| F-FABRIC-03 | 新增 owner 删除成员接口，完整 UUID、base revision、原同源/敏感验证；事务内删除相关 ACL、增加 revision、写审计；释放地址隔离保留 | 无钥残留不再阻断；旧预览拒绝；撤权须另行 apply 并核对内核 |
| F-FABRIC-01 | 每份计划显式警告宿主转发前置条件；不接管或自动放宽宿主防火墙 | Docker FORWARD DROP 环境中实测 spoke↔spoke 和 ACL 拒绝；warning 不是自动防火墙诊断 |
| F-FABRIC-04 | 状态端点从实际成员表读取期望状态及网络 revision，区分 configured/unconfigured/unknown | configured 仅表示期望成员已登记，不得当作 committed 或内核可达 |
| F-PROV-01 | Hub 镜像内附同平台构建的 pierops-config；CLI 错误补充固定失败阶段码；下面提供同挂载/同 UID 的操作流程 | 实际 Hub 镜像内执行工具；不修改 Docker 私有存储祖先权限、不放宽安全校验 |
| F-OPS-01 | 横幅区分 Agent 服务账户与命令执行账户，并说明本地能力/文件根限制 | 终端实际 id 仍是非 root 执行用户；旧 Komari 的 MOTD 可能另有来源，不覆盖管理员或其他实例的横幅 |
| F-OPS-02 | 任务查询按公开字段投影关联 ClientInfo；批量结果同步包含 client_info | 名称/CPU/OS 与 BasicInfo 一致；不返回 token、私有备注或计费信息 |

元数据写操作与计划下发在单 Hub 中串行，避免中途编辑成员、ACL 或公钥后将旧计划误当作最新计划。数据库事务不能覆盖远端 Helper 的换钥；因此明确保留“本机已变更、Hub 登记失败”的人工核对路径。

F-OPS-02 已确认的源码问题是任务结果查询没有关联 ClientInfo；本轮不改 BasicInfo 字段白名单或节点身份。若复验中 Client 数据库列本身仍为空，应另查上报错误与身份关联，不能把查询关联修复当作已经排除了所有回填原因。

## 已完成的源码验证

修复代码提交为 `a231fddcfad724a2e1b2b28274e945bd2898c78d`。[CI #81](https://github.com/realLeoKnox/pierops/actions/runs/47323365729) 五项全部成功：完整 Linux 测试/竞态/静态/公开仓库检查、三节点 Linux netns、漏洞扫描、独立离线工具容器、实际 Hub 镜像及其内置工具启动。文档后续提交不改变这些源码。此次未更新或登录五台测试服务器，下列实机复验仍全部待执行。

## 0. 验收前准备

1. 只使用授权的五台测试机，私有清单保存角色与地址映射；公开记录只写 H、Core、Spoke-A、Spoke-B、Probe。不要提交口令、Cookie、CA 私钥、数据库或真实清单。
2. **开始前**记录系统、服务、容器、磁盘余量、主路由、策略路由、自有 nft 表及宿主防火墙；上一轮补拍的 as-is 记录不能冒充本轮部署前快照。保留恢复入口与原业务检查项。
3. 停机维护窗口内分别备份 Hub 数据、PKI 账本、机器身份 Fence、配置 Fence、Agent 身份和配置状态；独立水位不得随数据库一起回滚。确认所有证书真实有效期与续期状态。
4. 固定本轮修复提交构建，Hub 镜像内确认工具存在，Agent 使用对应架构产物。先更新隔离测试环境，不覆盖既有 Komari 服务。保留原配置、单元文件及镜像摘要。
5. 本轮新增地址隔离表，会在 Fabric Store 初始化时迁移。维护后先查询网络列表，使迁移完成，再恢复变更操作。不要直接改 SQLite；不要用旧版 Hub 继续释放/分配地址来绕开隔离记录。

先完成源码关口：

```sh
make test
make test-race
make vet
make fmt-check protocol-check ui-check
make vuln check-public
```

完整 Linux 检查、三节点 netns 与真实 Hub 镜像内工具 smoke 以当前提交 CI 为准。macOS 的既有平台限制不能用来删断言；本地通过也不代替以下实机步骤。

## 1. 修复版 Hub 容器及 Provisioning 工具

先用独立镜像标签构建 `Dockerfile.hub`。容器挂载仍按实际审核后的 Compose overlay 配置，不把凭据、私钥或真实 manifest 放进构建目录。

```sh
docker build -f Dockerfile.hub -t pierops-hub:retest .
docker run --rm --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges --entrypoint /app/pierops-config \
  pierops-hub:retest --help
```

离线检查/初始化应复用 **同一个 Hub 镜像、服务 UID、容器内路径及挂载**。下面的私有 overlay 必须已把 data、keys、PKI、机器身份状态、独立配置 Fence 挂载到原有审核路径；镜像使用上面实际构建的标签。将 manifest 路径替换成容器内真实绝对路径。

```sh
docker compose -p pierops-retest -f compose.yaml \
  -f /secure/pierops-test/overlay.yaml stop hub
docker compose -p pierops-retest -f compose.yaml \
  -f /secure/pierops-test/overlay.yaml run --rm --no-deps \
  --entrypoint /app/pierops-config hub check \
  --manifest /config/deployment.json
```

`check` 只诊断已有状态，缺少初始状态会失败。只有**全新、空配置历史与空独立 Fence** 才运行 `init --manifest ... --confirm-instance 实际实例ID`；已启用环境绝不再次 init。`pending_forward` 等异常先按 [CONFIG-TOOL](CONFIG-TOOL.md) 复核，禁止删状态。检查 ready 后再 `up -d hub`，确认原 UUID、revision、审计和业务均保留。

要求：私有目录 0700，私有文件 0600，服务 UID 可访问，keys 只读、data/Fence 可写，所有祖先目录满足原安全约束。使用 Docker 挂载访问数据，不直接穿越 `/var/lib/docker/volumes`，不为排障给 Docker 存储目录 chmod。水位与业务数据保留独立挂载。

错误 `stage=manifest / signer_and_key_inventory / database_open / existing_schema / configuration_schema / fence_initialize / fence_recover` 只定位检查阶段，不是根因证明；不会打印文件路径、密钥或原始错误。先检查 UID、目录、路径、WAL 与现有锁，禁止靠放宽权限、删除锁文件或水位解除拒绝。

## 2. 换钥复验（最高优先级）

准备 Core 与两个可通信 Spoke，记录网络 revision、每节点本地公钥、Hub allocations 与现有握手；旧公钥公开但完整配置仍私有保留。所有 API 请求走真实 HTTPS，使用已验证的 Server CA、owner 会话和启用时的二次验证。会话使用 0600 Cookie 文件，不把密码/Token 放命令行、浏览器持久存储或公开证据。

请求顺序：

1. GET `/api/admin/fabric/networks/NET_ID/plan`，私有保存旧 base_revision/plan_digest。
2. POST `/api/admin/fabric/nodes/NODE_UUID/rotate-key`，JSON 为 `{"interface":"pf0","confirm":"ROTATE"}`，**本次故意省略 network_id**。
3. 核对本地新公钥、Hub allocations、公钥对应网络 revision 均已改变。用第1步旧预览 apply 必须409，且不应有新 stage/apply 派发。
4. 重新 GET plan，核对 Core Peer 已是新公钥；按原 apply 接口提交新 base_revision 与 confirm_digest，等待全部 committed。
5. 在每个相关节点直接 `wg show pf0 public-key`、`wg show pf0 peers`、`wg show pf0 latest-handshakes` 核对：新钥握手成功、旧公钥不再出现在存活 Peer 集合；已允许业务恢复，未允许业务继续失败。单凭 API 200/committed 不算通过。
6. 以独立测试身份核查缺 confirm 返回400；启用2FA但缺有效验证码返回401；显式 network_id 与接口/成员不符返回404且本地钥未改变；无 network.key.rotate 授权拒绝且本地钥不变。
7. 已授权的隔离故障用例在本机换钥后造成 Hub 登记失败：响应必须报错，不能显示完整成功。**不要再次 rotate-key**；恢复 Hub 存储后，对同一接口调用 keygen，同步已经生成的公钥，再重新预览/apply。连续两次相同公钥 keygen 不应重复递增 revision。

故障注入只用于有备份的测试实例，不手改生产库、删除 Fence 或直接恢复旧私钥。换钥恢复是继续信任新钥的向前恢复，不恢复旧钥信任；Hub 登记后仍未下发的旧 Peer 不能据此宣称已撤销。

## 3. 无钥残留与成员移除复验

先创建一个本地未启用网络写、没有公钥的 Probe allocation，确认计划因其缺钥而 blocked；记录当前网络 revision。

新接口：

```text
DELETE /api/admin/fabric/networks/NET_ID/members/NODE_UUID
Content-Type: application/json
X-2FA-Code: 仅在该用户启用二次验证时提供

{"confirm_uuid":"完整目标NODE_UUID","base_revision":当前网络revision}
```

预期：owner 成功，operator403、跨站403、UUID不匹配400、旧 revision409、已启用2FA但无有效验证码401。删除同时清理该成员的网络 ACL、递增 revision，并留下 `network.member.remove` 审计；其他网络和节点不变。

返回 `requires_plan_apply=true`、`address_quarantined=true`。确认新预览不再包含 Probe 且 ready，旧预览拒绝；给新节点显式申请旧地址必须冲突，自动分配也不能复用该地址。隔离地址当前无自动回收接口，容量耗尽应另行评审，禁止手删隔离表。

再对一个真正有钥的 Spoke 做退役测试：保存原 Peer/ACL，移除成员，重新预览/apply **所有存活节点**；检查 Peer、AllowedIPs 和 ACL 均无该节点，原身份/私钥发起业务不能穿过存活网络。撤销机器 mTLS 身份是另一项控制面操作，不能代替 WireGuard 数据面撤权。

删除不向已移除或离线机器发送清理，不保证其残留接口立即消失；离线存活节点重新上线前也需带外隔离、应用新计划并核查。带外清理退役节点必须核对资源所有权。删除 Core 会使星型网络缺核心，应先配置替代 Core 或接受明确停网，不能要求计划忽略 blocker 自动放宽。

## 4. Docker 宿主转发与状态

计划预览必须展示宿主防火墙 warning。先只读检查实际 Core 上 iptables/nftables 的 forward hook、默认策略和既有安全规则，保留快照；不要只凭 WireGuard 握手判断转发。

分别验证：Spoke↔Core、Spoke↔Spoke；已允许 ICMP/TCP 通、未允许 TCP 仍拒绝。如果宿主 DROP 阻断，按该机器现有防火墙管理方式，由运维显式加入只匹配该 Fabric 接口/网段的转发规则并复测，结束按精确规则句柄恢复。**不要 flush、全局改 ACCEPT 或插入无范围的放行规则。** PierOps 不自动改宿主规则；有其他 forward base chain 时仍可能受其阻断。

GET `/api/admin/fabric/nodes/NODE_UUID/status`：成员节点为 configured，并附实际网络 revision；无分配为 unconfigured，无法读取期望元数据为 unknown。Observed 的 permission_denied 应保留，不能通过抬升普通 Agent 权限掩盖。另查 plan runs、Helper 和内核，三者不可混称同一种状态。

## 5. 运维、界面与此前未测项

| 项目 | 操作与通过标准 |
| --- | --- |
| 权限提示 | 更新 Agent 后检查新横幅；服务账户与命令执行账户分开，真实终端 id 为非 root；文件仍受允许根约束。若出现别的域名，定位旧 Komari 服务/系统 MOTD 来源，不直接覆盖全机 MOTD |
| 基础信息 | 等待一次成功 BasicInfo，上报 CPU/OS 与任务结果 client_info 一致；管理员名称仍保留，不允许 Agent 覆盖。响应不得出现 Agent token、私有备注/计费值 |
| 浏览器管理 | 真实 HTTPS 登录、创建/查看节点、配置草稿→预演→复核→二次验证→发布、390px宽度，不能以模拟接口代替 |
| 根外上传完成 | 仅针对专门准备的空测试目录，执行 init/chunk/merge，完成阶段必须拒绝；前后只读核查目标文件未创建、允许根内上传仍成功；init200不等于越界写成功 |
| 票据/配置负面专项 | 保留原过期/重放/跨节点/篡改自动化；需要实机证据时用独立探针身份与明确构造工具，不关闭mTLS或泄露票据私钥；未执行则记 NOT TESTED |
| Fabric 吞吐 | 先移除残留分配使计划ready；仅临时放行指定两节点的测试端口，绑定私网地址，短时限 iperf3；记录方向/并发/CPU/丢包，结束删ACL并apply，确认新连接重新被拒 |
| 自动续期 | 记录每个节点实际NotBefore/NotAfter、序列号和generation；保持原UUID，跨45%–55%窗口观察新钥/新证书确认和旧钥退役。核对Hub登记/审计与Agent活动代际，重连本身不算续期 |
| 长稳 | 24–72小时检查崩溃、RSS增长、断网恢复、证书/配置到期、本机基础参数回退；不修改共享宿主时钟来模拟已完成真实续期 |

## 6. 交付、停止与恢复

本轮测试记录使用 PASS / FAIL / BLOCKED / NOT TESTED / INCONCLUSIVE，保存时间、实际版本、前置状态、预期/实际、脱敏证据位置；旧报告不重写。本地/CI回归通过不能把上表实机项目自动改成PASS。

优先关闭 F-FABRIC-02/03，然后复测宿主转发、配置工具、状态及基础运维，最后补浏览器、吞吐、续期和长稳。任一发现仍可复现即保留开放，不进入 P10.6-B、Executor、P11/P12。

失败时先停止后续变更并保留日志/审计/身份与Fence；业务恢复按已记录的精确规则和原服务配置操作。二进制回退不得伴随旧数据库/身份/水位回滚，也不得在旧版继续释放隔离地址。不可确认一致性时保持拒绝并带外审查，禁止删除Fence、放宽权限或启用Legacy来获取绿色结果。

## 2026-12-17 补充 · Fabric 页面复验

使用包含本节改动的 Hub，记录实际提交和镜像 ID。先在隔离测试网络准备可丢弃的 spoke、独立管理通道和恢复快照。下列动作与上文对应的 API 验收共用一次变更，不要在两个入口重复换钥或移除。

1. 分别以普通账号和 owner 打开 Fabric。普通账号无编排入口。对同一节点点「观测」，核对列表和详情的成员登记状态与 status 中的 planned_state 一致。观测失败或响应节点不符应显示未知。登记状态与内核 Peer 分开记录。
2. 在网络 A 预览并填写摘要，核对宿主转发警告。在慢网络下切到 B，旧成员和预览应消失，迟到的 A 响应不能恢复下发按钮。切回 A 后重新预览。
3. 选择测试 spoke，在「轮换密钥」核对网络、接口、版本、地址和完整 UUID。先输入测试值并取消，重开须为空。启用 2FA 时留空提交须被拒绝，核对公钥和版本未变。确认目标后输入 ROTATE 和有效验证码，仅提交一次。按上文 F-FABRIC-02 核对公钥、重新预览和下发。响应不明确时停止重复换钥，先核对节点与 Hub 登记。
4. 两个标签打开相同网络，在旧页准备「移除成员」，输入短 UUID 应留在弹窗。本次用另一页做可恢复的成员配置变更并确认 revision 已增加。回旧页输入完整 UUID 和有效验证码，预期 409、无自动重试、成员仍在。核对刷新后的版本和目标，重新确认移除。按 F-FABRIC-03 检查关联 ACL、地址隔离、审计、重新下发和存活节点实际 Peer。移除核心节点的警告只需查看后取消。
5. 记录脱敏后的版本、响应码、计划结果和每台存活节点的核对结论。禁止归档含验证码、Cookie 的请求或截图。若出现误目标、重复提交、旧 Peer 残留或离线节点未处置，停止扩大范围并按上文恢复流程处理。

## 2026-12-17 补充 · 受管接口只读核对

在隔离环境按 [Fabric 启用条件](FABRIC.md)准备一个核心和两个 spoke。使用完整提交、独立恢复通道与可回退快照。同一轮换钥、移除和恢复共用上文的变更，不重复执行。

1. 先确认默认关闭、旧 Helper 或无权限时不会给出一致结论。普通角色访问核对端点应为 403。启用后核对允许流量确实可达、拒绝对照确实阻断，记录接口、脱敏指纹、版本、时间和实际进程版本。
2. 用 owner 在核心及各 spoke 点「核对 Peer」。核对核心各 /32 和 spoke 的单个核心 Peer。将页面与同一时段本机的 `wg show pf0 public-key`、`wg show pf0 allowed-ips` 和转发状态独立比对。以实际接口名替换 pf0，不采集 dump、私钥或预共享密钥。
3. 在移除期望成员后、重新下发前检查核心。旧键若仍在，应显示多余且命中移除记录，Hub 与 Helper 版本应有区别。旧记录无指纹时只能标为多余。重新下发幸存者后再次检查，旧 Peer 和相关前缀应消失。另查 nftables、ACL 及原有可达路径是否阻断。退役节点需带外处置。
4. 在其他页变更版本或切换网络，旧结果不得被当作新网络证据。检查宿主默认 DROP 的风险提示，无法读取策略时记录未知。不得为了验收放宽宿主防火墙。
5. 恢复成员后复查新地址、预期键和允许流量。出现旧 Peer 残留、版本不明、未知结果或原本就不通时，不得判定撤权验收通过。
