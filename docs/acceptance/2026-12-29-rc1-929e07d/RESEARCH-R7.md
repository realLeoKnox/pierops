# PierOps RC1 · R7 Fabric 实机测试精确操作手册

- 基线：`929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd`（本地仓库 `repo/`，只读调研，未连接任何服务器）
- 依据：`docs/FABRIC.md`、`docs/acceptance/FABRIC-MONITORING-R1.1-REVIEW.md`、`docs/acceptance/FABRIC-CLEANUP.md`、`docs/acceptance/FABRIC-MONITORING-R1.1-C2.md` 及 C2 定向补测报告、`hub/web/fabric/*`、`hub/internal/fabric/*`、`hub/web/router/router.go`、`agent/server/fabric.go`、`agent/internal/nethelper/*`、`packaging/agent/*`、`scripts/test-fabric-netns.sh`
- 旧脚本参考（只读，不可原样复用）：`~/workspace/pierops-acceptance/deployment/fabric-prep.sh`、`m02-fabric-apply.py`。两者写死了旧验收的地址/UUID/密码文件路径，且缺 R7 必需的两项新开关（见 §2.3、§3.3），只能借流程顺序，不能借参数。
- 约定：下文 `<HUB>` = 测试 Hub 的 HTTPS 源（如 `https://hub-test.example:PORT`），`<uuid-core/spoke1/spoke2>` = 三节点 UUID，`<nid>` = 网络 ID。所有真实地址、UUID、Cookie、动态码只进受限证据，不进公开报告。

## 0. 进入前（隔离与基线登记）

按 `FABRIC-CLEANUP.md` 先登记再动手，R1.1 首轮的教训是接口删了、策略规则和 nftables 表还留着，下一轮 Helper 因所有权不明拒绝接管：

1. 逐机登记：机器别名、netns（如有）、资源类型、唯一标识、创建者、UTC 时间、回收责任人；保存运行前只读基线（`ip link`、`ip -4 rule show`、`ip -4 route show table all`、`nft list tables`、监听端口、既有服务清单），与本轮临时资源重名（接口 `pf*`、路由表 `51800..51899`、nft 表 `inet pierops_fabric_<iface>`、CIDR）先停下重新规划。
2. 记录测试进程的 euid、umask、临时目录归属。R1.1 在 umask `0002` 下出现权限拒绝、`022` 对照通过；可在独立测试进程用 `022`，敏感目录/文件仍须 `0700`/`0600`。不要改宿主默认 umask、不要放宽检查、不要对共享目录递归改权。
3. 隔离 Hub 首次启动先设 `PIEROPS_FABRIC_PAUSED=true`（§7.3），确认无残留计划/队列、通知关闭，再解除暂停做 setup。只跑一个调度实例。
4. 核心节点宿主 FORWARD 前置检查（`FABRIC.md` §9.1，F-FABRIC-01）：Docker 宿主默认 `FORWARD DROP` 会静默阻断 spoke↔spoke 转发，PierOps 不改宿主防火墙。apply 前先查宿主策略，必要时由管理员显式放行 `-i pf0 -o pf0 -j ACCEPT` 并登记为本轮临时规则、清理时回收；`committed` 不证明端到端可达，必须实测放行与拒绝两条路径。
5. 时钟：Hub 与各节点偏差须 < 1 分钟，否则 inspection 采样被判不可用（§7.1）；票据有效期 90 秒。

## 1. net-helper 部署要求

### 1.1 二进制与依赖

- 构建：仓库根 `make net-helper` → `bin/pierops-net-helper`（`agent/cmd/net-helper`）。实机须用与 Hub/Agent 同一提交、目标架构的构建，记录 SHA-256 与 `BUILD.json`（若用验收包）。
- 系统依赖：Linux 内核 WireGuard、`wireguard-tools`（`wg`）、`nftables`（`nft`）、`iproute2`（`ip`）。旧脚本 `fabric-prep.sh` 只装了 `wireguard-tools`，R7 逐项确认三者都在。
- Helper 只在 Linux 有内核后端；非 Linux 直接报错。普通 Agent 不需要 `CAP_NET_ADMIN`，特权只给 Helper。

### 1.2 策略文件 `/etc/pierops/net-helper.json`

字段以 `agent/internal/nethelper/policy.go` 的 `Policy` 为准，示例 `packaging/agent/net-helper.example.json`：

```json
{
  "node_uuid": "<本节点 UUID>",
  "hub_public_key": "ed25519:<Hub 签名公钥>",
  "socket_path": "/run/pierops/net-helper.sock",
  "state_dir": "/var/lib/pierops-net-helper",
  "allow_inspection": true,
  "allowed_interfaces": ["pf0"],
  "allowed_cidrs": ["10.66.0.0/16"],
  "min_route_table": 51800,
  "max_route_table": 51899,
  "confirm_timeout_sec": 60,
  "allowed_uids": [<运行 pierops-agent 的用户 UID>]
}
```

逐项要求：

| 字段 | 要求 |
|---|---|
| `node_uuid` / `hub_public_key` | 必须与本机身份一致。旧脚本从 `/var/lib/pierops-agent/identity/active_generation` 指向的 `identity.json` 取这两项，这个取法可沿用；值本身不进报告。Helper 独立验 Hub Ed25519 票据（签名、节点 UUID、动作、参数摘要、有效期、防重放 nonce），Hub 不能远程放宽本机策略。 |
| `socket_path` | 默认 `/run/pierops/net-helper.sock`，须与 Agent 的 `fabric_helper_socket` 一致（§2）。Helper 启动时建父目录 `0750`、绑 socket 后 `chmod 0660`（`server.go` Serve）。 |
| `state_dir` | 默认 `/var/lib/pierops-net-helper`，Helper 强制 `0700`；私钥 `<state_dir>/keys/<iface>.key` 为 `0600` 原子写、永不外传；`replay.json`（防重放缓存）`0600`；事务状态 `<state_dir>/state/<iface>.json`。 |
| `allow_inspection` | **R7 必须显式 `true`**，默认 `false`。为 `false` 时 `inspect_managed` 被 Helper 拒绝（`managed inspection disabled or invalid`），巡检/核对全部不可用。旧 `fabric-prep.sh` 没有这一项——这是旧脚本与 R7 的关键差异之一。 |
| `allowed_interfaces` | 只允许 `pf0..pf99`；写了就只放行列出的接口。R7 用 `pf0` 就只写 `["pf0"]`，不要图省事放宽。 |
| `allowed_cidrs` | 至少一项，且必须是私网（RFC1918 或 `100.64.0.0/10`）；网络 CIDR 必须落在其内，否则 stage/apply 被本机策略拒绝。 |
| `min/max_route_table` | 默认 `51800..51899`；网络的 `route_table` 必须落在其内。 |
| `confirm_timeout_sec` | 默认 60，合法 `10..300`。apply 后未在期限内收到签名 `commit`，watchdog（5 秒周期）或重启恢复自动回滚到上一 committed 状态。旧脚本写 120，R7 用示例的 60 即可；若改，记录理由。 |
| `allowed_uids` | `SO_PEERCRED` 调用方 UID 白名单，解析 JSON 前即校验。写运行 Agent 的那个用户的 UID（旧脚本取 `opsx` 的 UID，方法可沿用）。为空时只放行 `uid==0` 或与 Helper 同 UID——不要留空。 |

策略文件权限：旧脚本 `root:root 644`。文件内无私钥，但含节点 UUID 与 Hub 公钥；R7 建议 `root:root 600`（Helper 以 root 读），至少不宽于 `644`，并记录实际值。

### 1.3 systemd 单元

以 `packaging/agent/pierops-net-helper.service.example` 为准（旧脚本的单元与之基本一致）：

```ini
[Unit]
Description=PierOps Fabric Isolated Network Helper (P8)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/pierops-net-helper --config /etc/pierops/net-helper.json
RuntimeDirectory=pierops
RuntimeDirectoryMode=0750
StateDirectory=pierops-net-helper
StateDirectoryMode=0700
CapabilityBoundingSet=CAP_NET_ADMIN
AmbientCapabilities=CAP_NET_ADMIN
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/run/pierops /var/lib/pierops-net-helper
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
```

要点：

- 单元**没有 `User=`，即以 root 运行**，靠 `CapabilityBoundingSet`/`AmbientCapabilities` 只留 `CAP_NET_ADMIN` + `NoNewPrivileges`/`ProtectSystem=strict` 收边界。不要给 Helper 加其他 capability，不要去掉沙箱项来"修"权限问题。
- **socket 组权限陷阱（R7 必查）**：Helper 以 root 建 `/run/pierops`（`0750 root:root`）和 socket（`0660 root:root`）。若 Agent 以非 root 用户运行且不在 root 组，即使 `allowed_uids` 写对了，Agent 也穿越不了目录、连不上 socket，转发直接 `permission denied`——`allowed_uids` 是连接建立后的第二道校验，救不了文件权限。`packaging` 的 Agent 示例是 `User=pierops`，与 Helper 示例直接组合就有这个冲突，部署前必须选定一种并验证：
  - 方案 A（推荐）：Helper 单元加 `Group=<Agent 用户组>`（仍 `User=root`），使 RuntimeDirectory 与 socket 的组为 Agent 组，`0750`/`0660` 的组权限正好放行 Agent 用户、仍挡其他用户。
  - 方案 B：Agent 以 root 运行（旧 Debian 示例路线），`allowed_uids:[0]`。边界弱于 A，须记录理由。
  - 禁止方案：把 socket/目录放宽到 `0666`/`0755`。
- 启动顺序与恢复语义：Helper 启动先 `RecoverExpired`（回滚过期 pending）再 `RestoreCommitted`（重放已提交配置），然后才绑 socket。**不要在待确认事务（apply 已发、commit 未到）中重启 Helper**；加载新策略（如改 `allow_inspection`）按维护流程在隔离环境重启，并预期已提交接口被重放。
- 旧脚本顺序可沿用：写策略 → 写单元 → 改 `agent.json` → 存 nft/路由/rule 基线快照 → `daemon-reload` → `enable --now pierops-net-helper` → 重启 Agent。

### 1.4 部署后核对（每节点）

```sh
systemctl is-active pierops-net-helper pierops-agent
ls -ld /run/pierops /var/lib/pierops-net-helper
ls -l /run/pierops/net-helper.sock
sudo -u <agent-user> test -w /run/pierops/net-helper.sock && echo socket-writable
journalctl -u pierops-net-helper --no-pager -n 20   # 应见 listening on ... (state_dir=...)
wg show interfaces; ip -4 rule show; nft list tables   # 与运行前基线比对，此时不应有 pf0
```

判据：两服务 active；socket `srw-rw----` 且属组能放行 Agent 用户；`test -w` 通过；基线无本轮残留。任一不符先修部署，不要带病进 §4。


## 2. agent.json 中的 Fabric 开关

字段定义在 `agent/cmd/flags/flag.go`，分发逻辑在 `agent/server/fabric.go`。R7 每节点 `agent.json` 至少确认：

```json
{
  "disable_web_ssh": false,
  "enable_network_read": true,
  "enable_network_write": true,
  "enable_network_key_rotate": true,
  "fabric_helper_socket": "/run/pierops/net-helper.sock",
  "node_uuid": "<本节点 UUID>",
  "hub_public_key": "ed25519:<Hub 签名公钥>"
}
```

| 字段 | env / flag | 作用与关掉的后果 |
|---|---|---|
| `disable_web_ssh` | `AGENT_DISABLE_WEB_SSH` | **总开关**。为 `true` 时 `Allows()` 对一切动作返回 false，Fabric 全部被本机策略拒绝（`fabric capability ... is disabled by local policy`）。监控示例 `agent.monitoring.example.json` 里它是 `true`，R7 节点必须改 `false` 并记录——这是从监控模式切到运维模式的显式动作。 |
| `enable_network_read` | `AGENT_ENABLE_NETWORK_READ` / `--enable-network-read` | `network.read`：只读发现（`status`/`discover`，Agent 本地执行 `wg show all dump`，私钥/PSK 解析时即丢弃）**和**受管核对（`inspect_managed`，转发 Helper）。关掉则 status 与 inspection 都被拒。旧 `fabric-prep.sh` 没开这一项——R7 必须补，这是旧脚本与 R7 的第二个关键差异。 |
| `enable_network_write` | `AGENT_ENABLE_NETWORK_WRITE` / `--enable-network-write` | `network.interface.write`：keygen、stage、apply、commit、rollback 转发 Helper。默认 `false`。 |
| `enable_network_key_rotate` | `AGENT_ENABLE_NETWORK_KEY_ROTATE` / `--enable-network-key-rotate` | `network.key.rotate`：独立开关，只管 rotate-key。只测组网+巡检可不开；测轮换必须开。 |
| `fabric_helper_socket` | `AGENT_FABRIC_HELPER_SOCKET` / `--fabric-helper-socket` | 默认 `/run/pierops/net-helper.sock`，须与 Helper `socket_path` 一致。 |
| `node_uuid` / `hub_public_key` | `AGENT_NODE_UUID` / `AGENT_HUB_PUBLIC_KEY` | 开 `network.read` 的前置（`FABRIC.md` §2.1）；与 Helper 策略里同名项一致。 |

注意：

- Agent 只做转发与本地策略门，写操作把 Hub 签发的 `FabricOperation` 原样转给 Helper 独立验签；Agent 本地开关开着不等于 Hub 侧有权限（§3.1），两边都要满足。
- 改完重启 Agent，确认上报能力含 `network.read`、`network.interface.write`（及按需 `network.key.rotate`）；`agent.json` 权限沿旧脚本 `root:<agent组> 640`。
- Hub 侧动作名对照：`network.read` / `network.interface.write` / `network.peer.write` / `network.acl.write` / `network.key.rotate` / `hub.manage`（`hub/internal/access/access.go`）。owner 恒允许；operator/viewer 须按节点单独授权，跨节点一律拒绝并审计。

## 3. Hub API 通用约定

路由注册在 `hub/web/router/router.go` 的 `/api/admin` 组下，全部经 `RequireRole(RoleAdmin)` + `RequirePlatformAccess()` + `RequireAdminMutation()`。

### 3.1 鉴权分层（实测时逐条对）

- **owner 专属**（不在白名单内，须 `hub.manage`）：networks 的增查、allocate、members 配置/删除、acls、plan、apply、runs、inspection、snapshots、alerts、patrol、notices、overview。非 owner 调用预期 `403`。
- **白名单例外**（handler 内自查节点权限）：`GET /fabric/nodes/:uuid/status`（查 `network.read`）、`POST /fabric/nodes/:uuid/keygen`（查 `network.interface.write`）、`POST /fabric/nodes/:uuid/rotate-key`（查 `network.key.rotate`）。无该节点授权预期 `403 Operation not permitted`。
- **apply 额外预检**：派发前对全部受影响节点查 `network.interface.write` + `network.peer.write`，有 ACL 规则时再加 `network.acl.write`；任一缺失整体 `403`、零派发。
- **patrol / notices 的 POST 只认 owner 登录会话**：带 API Key 或任何 `Authorization` 头一律 `403 owner session required`（哪怕同时带会话 Cookie）；GET 则 API Key 可读。启用（`enabled:true`）还须过敏感 2FA：账号已启用 2FA 时带请求头 `X-2FA-Code: <6位码>`，缺失/错误预期 `401` 且无计划变更；账号未启用 2FA 时放行。停用不需要动态码。
- **成员删除、rotate-key** 同样过敏感 2FA（`401`）。
- 登录：`POST /api/login` `{"username":"...","password":"..."}` 换 `session_token` Cookie；后续请求带 Cookie 且 `Origin` 与 Hub 源一致（mutation 有同源校验，跨源预期 `403`）。旧脚本 `m02-fabric-apply.py` 的登录→Cookie→顺序调用骨架可借，地址/凭据/UUID 全部换成本轮隔离环境的值。

### 3.2 响应包络与 revision 规则

- 成功：HTTP `200`，`{"status":"success","message":"","data":{...}}`；失败：`{"status":"error","message":"...","data":null}`。apply 执行失败且已有运行记录时，错误响应仍带 `data`（运行详情）。
- 网络 `revision` 从 `1` 起，**每次期望状态变更 +1**：allocate（新分配）、成员配置、keygen/rotate 实际换钥登记（同钥重试幂等、不递增）、ACL 增删、成员删除；apply 成功 commit 后 CAS 递增到 `base_revision+1`（即预览的 `target_revision`）。推论：任何一步之后旧预览的 `base_revision`/`plan_digest` 立即失效，apply 前必须重新预览，不要复用旧 digest。
- 计划预览本身不改任何状态；相同状态重复预览 `plan_digest` 一致（确定性摘要，排除随机 plan_id）。

## 4. 组网主路径：创建 → 成员 → keygen → 预览 → apply

以下顺序即旧脚本验证过的顺序，按 R7 参数重走一遍；每步记录状态码与 `data` 关键字段（脱敏）。

### 4.1 创建网络

```http
POST /api/admin/fabric/networks
{"name":"r7-fabric","cidr":"10.66.0.0/16","interface_name":"pf0","route_table":51820}
```

- 校验：`name` 匹配 `[a-z0-9][a-z0-9-]{0,31}` 且唯一；`cidr` 私网 IPv4、`/16`–`/29`；`interface_name` 为 `pf0..pf99`（省略默认 `pf0`）且唯一；`route_table` 在 `51800..51899`（`0` 默认 `51820`）且唯一。CIDR 须落在每节点 Helper 的 `allowed_cidrs` 内，接口/路由表须落在 Helper 允许范围内，否则 §4.6 stage 被本机拒绝。
- 预期：`200`，`data.id=<nid>`、`data.revision=1`。非法参数 `400`；与既有网络 CIDR 重叠 `409`。
- 查：`GET /api/admin/fabric/networks`。

### 4.2 分配成员 IP（加入）

```http
POST /api/admin/fabric/networks/<nid>/allocate
{"node_uuid":"<uuid-core>","preferred_ip":"10.66.0.1"}
```

三节点依次 `.1/.2/.3`（或省略 `preferred_ip` 自动分配）。新分配默认 `role=spoke`、`listen_port=51820`，每次新分配 `revision+1`。同节点重复 allocate 幂等返回原分配（不递增）；同节点换 IP 预期 `409`，IP 被占/池耗尽 `409`，网络不存在 `404`，IP 不在可用主机段 `400`。已删除成员的地址进隔离表、永不自动复用（allocate 时跳过）。
查：`GET /api/admin/fabric/networks/<nid>/allocations`。

**顺序纪律**：不要为未启用/未就绪节点先建分配——无公钥的分配会让全网计划 `ready=false` 并阻断一切 apply（`FABRIC.md` §9.3）。三节点 Helper/Agent 就绪后再 allocate。

### 4.3 配置角色与端点

```http
PUT /api/admin/fabric/networks/<nid>/members/<uuid-core>
{"role":"hub","endpoint":"<core 公网 host:51820>","listen_port":51820}
PUT /api/admin/fabric/networks/<nid>/members/<uuid-spoke>
{"role":"spoke","endpoint":"","listen_port":51820}
```

- `role` 只能 `hub`/`spoke`（空默认 spoke）；把某节点设为 hub 会原子降级原 hub。`listen_port` 为 `0` 默认 `51820`，否则 `1024..65535`。`endpoint` 非空须 `host:port`；**core 的 endpoint 必须公网可达**，spoke 可空（靠 keepalive 25s 主动连 core）。
- 每次配置 `revision+1`。成员不存在 `404`，参数非法 `400`。

### 4.4 生成/登记本机公钥

```http
POST /api/admin/fabric/nodes/<uuid>/keygen
{"interface":"pf0","network_id":<nid>}
```

- 前置：该节点 `network.interface.write` 授权 + Agent `enable_network_write` + Helper 在线。`interface` 省略默认 `pf0`；`network_id` 可省略，Hub 按接口名找实际关联网络并登记公钥（给了但不匹配预期 `404`，且不在本地动钥之前就拒绝）。
- 预期：`200`，`data{interface,public_key,key_id,created}`。首次 `created:true`，已有钥 `created:false` 且返回现有公钥；公钥变化时登记并 `revision+1`，同钥重试不递增。私钥只在节点 `<state_dir>/keys/pf0.key`（`0600`），响应/日志/报告永不出现私钥。
- 失败分层：无授权 `403`；Agent 离线/不支持 v2 `503`；本机策略关 `403`；超时 `504`；Helper 拒绝或登记失败 `502`（登记失败时本地钥可能已变，须重跑 keygen 对账后再 apply，不要直接预览下发）。
- 三节点都 keygen 后再进预览；任一成员无公钥，计划必 `ready=false`。

### 4.5 ACL（可选，按用例）

```http
GET    /api/admin/fabric/networks/<nid>/acls
POST   /api/admin/fabric/networks/<nid>/acls
{"src_node_uuid":"<uuid>","dst_node_uuid":"<uuid>","protocol":"tcp","ports":[18082],"description":"r7"}
DELETE /api/admin/fabric/networks/<nid>/acls/<rule_id>
```

协议仅 `tcp`/`udp`/`icmp`，端口 `1..65535`；源/目标必须同属本网络，跨网络引用预期 `403`；增删各 `revision+1` 并改变 `plan_digest`。无 ACL 时受管接口默认拒绝（drop），预览会给 warning——测连通性前先想清楚要不要放行规则，别把默认拒绝误判成组网失败。编译语义：core 拿全网规则，spoke 只拿目标指向本节点的规则。

### 4.6 计划预览

```http
GET /api/admin/fabric/networks/<nid>/plan
```

预期 `200`，`data` 关键字段：`ready`、`errors[]`、`warnings[]`、`base_revision`、`target_revision=base+1`、`plan_digest`（64 位 hex）、`hub_node_uuid`、`nodes[]`（每节点 `role/address/spec{interface,address_cidr,listen_port,route_table,allowed_routes,peers,acl_rules,enable_forwarding,revision}`）。网络不存在 `404`。

`ready=true` 的充要条件（`planner.go`）：成员 ≥2、恰 1 个 hub、≥1 个 spoke、每成员公钥存在且格式合法且不重复、hub endpoint 非空。拓扑编译核对点：core 的每个 spoke Peer `AllowedIPs=[<spoke>/32]`；spoke 的 core Peer `AllowedIPs=[<网络 CIDR>]`、`persistent_keepalive_sec=25`；仅 core `enable_forwarding=true`。warnings 必含宿主 FORWARD 提醒——记录它，不要当错误。

负例（旧脚本同款，R7 保留）：先用错误 digest apply（§4.7），预期拒绝且零副作用，再用正确 digest。

### 4.7 Apply（三阶段）

```http
POST /api/admin/fabric/networks/<nid>/apply
{"base_revision":<预览 base_revision>,"confirm_digest":"<预览 plan_digest>"}
```

- 入参校验：`base_revision<=0` 或 digest 空 → `400`。权限预检不过 → `403`（§3.1）。
- 执行：Hub 重算计划 → 校验 `ready`、base_revision、digest → 建运行记录 → **Stage** 全节点预检（任一失败整体中止、零写入）→ **Apply** 先 core 后 spoke（失败逆序 rollback 已 apply 节点）→ **Commit** 全节点 + revision CAS。
- 预期成功：`200`，`data.status="committed"`，各节点 `committed`，网络 revision 变为 `target_revision`。
- 状态码分层：revision/digest 不匹配 → `409`（含错误 digest 负例；此时不应产生运行记录或内核变更，复查 runs 与节点接口确认零副作用）；计划未就绪 → `502`（`plan is not ready: ...`，注意不是 422）；stage/apply/commit 阶段失败 → `502` 且 `data` 带运行详情，`data.status` 为 `failed`/`rolled_back`/`partial_committed` 之一，节点级 `failed`/`unknown`/`rolled_back` 如实记录——**超时记 `unknown`，不许断言未执行**。
- 查运行：`GET /api/admin/fabric/networks/<nid>/runs`（最近 20 条）、`GET /api/admin/fabric/runs/<plan_id>`。
- apply 后节点侧核对（每节点）：`ip link show pf0`（UP、alias `pierops-fabric:pf0`）、`wg show pf0`（Peer 集合与 AllowedIPs 与计划一致、握手新鲜度；空闲未握手不等于故障）、`ip -4 rule show`（优先级 `10000..10099` 指向专用表）、`ip -4 route show table 51820`、`ip route show table main`（零 Fabric 残留）、`nft list table inet pierops_fabric_pf0`（三链默认 drop）、core 的 `/proc/sys/net/ipv4/conf/pf0/forwarding=1`、spoke 为 `0`。再做数据面：spoke↔core、spoke↔spoke（经 core 转发）放行路径 + ACL 拒绝路径各测一遍。

### 4.8 成员删除与密钥轮换（按用例）

```http
DELETE /api/admin/fabric/networks/<nid>/members/<uuid>
{"confirm_uuid":"<同一 uuid>","base_revision":<当前 revision>}
POST /api/admin/fabric/nodes/<uuid>/rotate-key
{"interface":"pf0","network_id":<nid>,"confirm":"ROTATE"}
```

- 删除：只改期望成员（地址隔离、关联 ACL 一并删、`revision+1`），响应 `requires_plan_apply:true`；**必须重新预览+apply 幸存节点并核查全部存活 Peer**，离线/被删节点靠带外复核，不宣称即时数据面撤权。`confirm_uuid` 不匹配或 revision 非正 → `400`；revision 过期 → `409`；成员不存在 → `404`；2FA 不过 → `401`。
- 轮换：须 `network.key.rotate` 授权 + Agent `enable_network_key_rotate` + `confirm:"ROTATE"`（缺失 `400`）+ 2FA。Helper 备份旧钥 `<iface>.key.prev` 后生成新钥，Hub 登记新公钥并递增 revision；随后必须重新预览+apply 把新公钥分发给对端，期间有短暂中断窗口。登记失败返回 `502` 时先重跑 keygen 对账。注：`FABRIC.md` §9.2 记录的是旧版缺陷（轮换后 IPAM 未同步），当前代码走 `changeNodeKey` 同步登记，R7 应实测验证该缺陷已关闭：轮换后 allocations 里公钥已变、revision 已递增、重新 apply 后握手恢复。


## 5. 三节点 netns 回归（仓库内测试）

在隔离 Linux 机器/VM 上以 root 跑，不要在生产节点上跑（会建 netns、网桥、veth）：

```sh
cd <repo>
sudo sh scripts/test-fabric-netns.sh
# 等价于：
# cd agent && GOWORK=off go test -tags=integration -v -count=1 ./internal/nethelper -run TestLinuxNetnsThreeNodeStarFabric
```

- 前置：root（`CAP_NET_ADMIN` + `ip netns`）、`iproute2`、`wireguard-tools`、`nftables`、`python3`、Go 1.26+。非 root 或缺 `ip`/`wg`/`nft`/`ping` 时用例 **Skip 而非 Fail**——证据里必须确认是真跑了（`-v` 输出含 `--- PASS: TestLinuxNetnsThreeNodeStarFabric`），Skip 不能记 PASS。
- 覆盖（`agent/internal/nethelper/linux_netns_integration_test.go`，1 hub + 2 spoke，underlay `198.18.250.0/24`，Fabric `10.66.0.0/16`，Helper 策略含 `allow_inspection:true`、`confirm_timeout_sec:10`、`allowed_uids:[0]`）：三节点 keygen 与私钥 `0600`；既有未纳管 `pf1` 接口 stage/apply/rollback 全部拒绝接管且原接口完好；真握手、策略路由、ICMP/TCP/UDP ACL 放行与真实监听端口下拒绝→放行→撤权→重授权闭环；spoke 经 core 转发；Peer 撤权；密钥轮换；Helper 崩溃 + 确认超时本地自动回滚。
- 清理：用例自带 cleanup（删 netns/veth/网桥 `br-p101`）；跑完按 §9 复核无 `p101-*` netns、`br-p101`、`veth-*` 残留。记录命令、退出码、耗时、Go 版本。

## 6. 只读发现（status）

```http
GET /api/admin/fabric/nodes/<uuid>/status
```

须该节点 `network.read` 授权 + Agent `enable_network_read`。预期 `200`，`data{node_uuid,planned_state,planned_note,observed}`：`planned_state` 为 `configured`/`unconfigured`/`unknown`（只表示期望成员登记，不证明下发或收敛）；`observed.status` 为 `available`/`no_interfaces`/`not_installed`/`permission_denied`/`unsupported`/`error`，Peer 只给 `preshared_key_set` 布尔，永不含私钥/PSK。Agent 非 root 且无 `CAP_NET_ADMIN` 时 `permission_denied` 是预期分类，不是故障；status 由普通 Agent 执行、不会自动转 Helper。离线/不支持 `503`，本机策略关 `403`，超时 `504`。

## 7. 巡检（inspection）API 与暂停行为

### 7.1 单成员核对 inspection

```http
POST /api/admin/fabric/networks/<nid>/members/<uuid>/inspection
{"base_revision":<当前网络 revision>}
```

- 前置链（全满足才有采样）：owner 会话（平台层）+ 该节点 `network.read` 授权 + Agent `enable_network_read` + Helper `allow_inspection:true` + 当前星型计划 `ready` + 接口已提交、带 PierOps 标记且 UP + Hub/节点时钟偏差 ≤1 分钟。接口名由 Hub 当前计划决定，请求体只有 `base_revision`。
- 预期成功：`200`，`data{sample_ref,network_id,node_uuid,desired_revision,expected_fingerprint,expected_forwarding,observed{interface,committed_revision,fingerprint,peers,forward_policy,observed_at},peers[]}`。Peer 状态 `match`/`missing`/`extra`/`allowed_ips_changed`/`removed_key`（多余 Peer 指纹命中本网络历史移除记录）。指纹为公钥 SHA-256，只展示指纹与前缀。`sample_ref` 供 §7.2 附带采样保存，5 分钟有效、绑定操作人/网络/revision/节点，Hub 重启即失效。
- 状态码：参数缺失/revision 非正 `400`；无 `network.read` 授权 `403`；网络/成员不存在 `404`；**`base_revision` 与当前 revision 不符（采样前或采样后变化）`409 network revision changed`**，刷新后重试；其余一律 `502 managed inspection unavailable`——包括计划未就绪、Helper 未开 `allow_inspection`、旧 Agent/Helper 不支持 `inspect_managed`、Helper 忙、接口未提交/被隔离、超时、响应超限（>64KiB）、时钟偏差 >1 分钟、格式异常。**注意 inspection 没有 422**；未就绪在这里是 502，不要与 §7.4 的巡检启用 422 混淆。
- 语义边界：采样是节点自报、各字段分次读，不能证明节点未被篡改；不查全部 ACL/策略路由/其他接口/离线节点，不能替代正反向流量验证。版本一致 ≠ 接口与策略一致。最后一个 spoke 被移除、无有效 core、未生成密钥时无法按完整计划比较，须本机独立复核。

### 7.2 快照与告警（巡检的落点）

```http
GET  /api/admin/fabric/networks/<nid>/snapshots
POST /api/admin/fabric/networks/<nid>/snapshots
{"base_revision":<当前 revision>,"sample_refs":["<inspection 返回的 sample_ref>", ...]}
GET  /api/admin/fabric/networks/<nid>/snapshots/<snapshot_id>
GET  /api/admin/fabric/networks/<nid>/alerts
POST /api/admin/fabric/networks/<nid>/alerts/<alert_id>/ack
{"last_snapshot":<所见最近异常快照 id>}
```

- 保存不联系 Agent、不改 revision；请求体上限 32KiB；每网络保留最近 30 份。状态码：revision 冲突 `409`；`sample_refs` 失效/重复/过期（观测 >5 分钟或超前 >1 分钟）`422`，整批拒绝、不会自动降级为仅配置保存；超限 `413`；网络不存在 `404`。
- 告警 ack：跨网络/已确认/已关闭/最近快照已变 → `409`。确认已阅不关闭异常。

### 7.3 `PIEROPS_FABRIC_PAUSED` 行为

进程级开关，在 Hub 启动时读环境变量（`hub/internal/fabric/background.go`），不在数据库里，还原数据库不会带回来：

| 取值 | 行为 |
|---|---|
| 未设置、`false`、`0`（大小写/首尾空格不敏感） | 允许执行经授权的后台计划 |
| `true`、显式空值、任何无法识别的值 | **暂停**（fail-closed） |

`compose.yaml` 已透传该变量，默认 `false`。改值必须重建进程/容器才生效。

暂停时：
- 不领取后台巡检、不领取通知投递、不为新快照排队通知；**拒绝新授权**：启用后台巡检或通知预期 `423 Fabric background work paused`。
- 已有计划/队列保留，owner 可查看与停用（停用取消待发通知）；已出站请求无法撤回；暂停期间错过的通知不补发，巡检迟到 ≥1 小时按 `expired` 关闭、不重放。
- `GET .../patrol`、`GET .../notices`、`GET /api/admin/fabric/overview` 的 `paused` 字段与交接摘要 `background_paused` 反映当前进程状态，R7 逐处核对一致。
- **不影响**：手动 inspection、全网核对、页面前台定时巡检、快照保存、网络写操作（apply 等）——它们各自受原权限控制。暂停不能替代网络隔离。

恢复流程（还原数据库场景）：隔离节点与出站 → 每实例设 `true` 重建 → 查总览暂停提示、各网络计划/通知/队列 → 逐一停用不应恢复的 → 移除变量重建 → 刷新复核。查询时刻的 `pending_closure`：已领取且期限到为 `interrupted`，未领取且距计划 ≥1 小时为 `expired`；查询本身不领取/关闭/重放。未停用且未过期的计划在解除暂停后可能继续跑——这是预期，证据里写明。

### 7.4 后台巡检 patrol

```http
GET  /api/admin/fabric/networks/<nid>/patrol
POST /api/admin/fabric/networks/<nid>/patrol
{"version":<GET 所见 plan.version>,"enabled":true,"base_revision":<当前 revision>,"minutes":15,"rounds":2}
POST /api/admin/fabric/networks/<nid>/patrol
{"version":<GET 所见 plan.version>,"enabled":false}
```

- 约束：每网络一个计划；`minutes` 仅 `15/30/60`，`rounds` `1..12`，成员 `2..256`（计划就绪蕴含 ≥2）；启用须 owner 会话 + 2FA（§3.1），且在事务内复核当前星型计划就绪；首次从下一个调度周期开始（Hub 每 30 秒检查，每轮上限 3 分钟，串行采样）；关浏览器/退出登录不撤销计划，停用后剩余轮数为 0 才算撤销；网络变更后须按新 revision 重新授权。部分采样成功记 `partial` 并生成快照；无有效采样/超时/revision 冲突/撤权/写失败终止后续轮次（outcome：`completed`/`partial`/`cancelled`/`interrupted`/`expired`/`stale`/`unavailable`/`denied`/`not_saved`）。每网络显示最近 30 轮。
- 状态码（R7 复验核心）：
  - 计划未就绪启用（单成员、双成员缺 core/endpoint/公钥等）→ **`422 star plan not ready for inspection`**，且**不创建计划、无成功授权审计**（GET 复核 `plan.version`/`remaining` 未变）。
  - `base_revision` 过期、`version` 过期、重复启用/重复停用、`minutes`/`rounds`/成员数超限 → **`409`**。
  - 暂停中启用 → `423`；非 owner 会话/API Key → `403`；2FA 缺失/错误 → `401`；网络不存在 → `404`；请求体非法/`enabled` 缺失 → `400`。
  - **停用永远可用**：计划启用后拓扑被改坏（删成员、失就绪）或暂停中，旧计划仍可停用预期 `200`——这是 CR-01 的关键回归点，不要只测启用侧。

### 7.5 通知 notices 与总览/交接

```http
GET  /api/admin/fabric/networks/<nid>/notices
POST /api/admin/fabric/networks/<nid>/notices
{"version":<所见 version>,"enabled":true,"channel":"<GET 所见 channel>","channel_revision":"<GET 所见 channel_revision>"}
GET  /api/admin/fabric/overview
GET  /api/admin/fabric/overview/handoff
```

- 通知默认关；内置 Webhook 需构建标签 `PIEROPS_NOTIFICATIONS=true` 才编入，编入不等于开启。启用须 owner 会话 + 2FA + 回传所见渠道与版本；渠道不可用/已变 `409`，暂停中启用 `423`，策略 version 过期 `409`。R7 若不测通知，明确记录保持关闭、队列为 0，不要顺手启用。
- overview 只读 Hub 库不调 Agent；handoff 导出 `pierops.fabric.handoff.v1` 脱敏 JSON 并写审计，审计失败 `503` 且不返回报告。覆盖分类 `unknown/stale/partial/complete` 不表示实时健康。


## 8. 复验点预期状态码速查（CR-01 / CR-02 及关联）

背景：R1.1 审查（`FABRIC-MONITORING-R1.1-REVIEW.md`）中优先级问题是单成员网络可启用无法采样的巡检；CR-01 已在开发分支修复（启用时校验计划就绪、前端提示、保留停用入口），本地回归已过，R7 在同版真实环境复验。逐项预期：

| # | 场景 | 入口 | 预期 | 附带核对 |
|---|---|---|---|---|
| 1 | 单成员网络启用后台巡检 | POST patrol `enabled:true`（带有效 2FA） | **422** | 无计划创建（GET `remaining=0`、`version` 不变）、无 `network.patrol.configure` 成功审计；前端「授权并启用」入口应被成员数提示挡住（`巡检至少需要一个核心和一个边缘成员`），API 直调仍须 422 |
| 2 | 双成员但未就绪（缺 core / core 无 endpoint / 任一无公钥 / 公钥重复）启用后台巡检 | POST patrol | **422** | 同上；先 GET plan 确认 `ready=false` 及 `errors` 具体项，逐个子场景各测一次，不要只测一种 |
| 3 | 有效双成员（计划就绪）启用后台巡检 | POST patrol | **200** | `remaining=rounds`；等首轮完成核对快照 samples/members 与 outcome；随后停用 `200`、剩余 0 |
| 4 | 旧网络版本启用（`base_revision` ≠ 当前 revision，计划本身就绪） | POST patrol | **409** | 无计划变更；注意与 #1/#2 的判定顺序：revision 先于就绪检查，版本过期时即使未就绪也应是 409，构造用例时分开变量 |
| 5 | 计划 `version` 过期 / 重复启用 / 重复停用 | POST patrol | **409** | GET 刷新 version 后可正常操作 |
| 6 | `minutes` 非 15/30/60 或 `rounds` 超 1..12 | POST patrol | **409**（不是 400） | 无计划变更 |
| 7 | 启用后拓扑改坏（删 spoke 至单成员 / 改角色失 core），再停用旧计划 | DELETE member 后 POST patrol `enabled:false` | **200** | 停用不查就绪状态；停用后 GET 剩余 0。注意删成员本身递增 revision 并要求 re-apply，顺序记录清楚 |
| 8 | 暂停中启用巡检/通知；暂停中停用既有计划 | `PIEROPS_FABRIC_PAUSED=true` 重建 Hub 后 POST patrol/notices | 启用 **423**；停用 **200** | GET patrol/notices/overview 的 `paused=true` 一致；手动 inspection 仍可用（证明暂停只管后台） |
| 9 | 单成员/未就绪时手动 inspection | POST inspection（revision 正确） | **502**（不是 422） | 与 #1 对照记录，证明两条路径状态码语义不同；页面全网核对该成员记「未知」，不标一致 |
| 10 | inspection 时 revision 已变（采样前改一次配置再用旧 revision 查） | POST inspection | **409** | 刷新成员列表后用新 revision 重查恢复 |
| 11 | 旧版本 Agent/Helper（不支持 `inspect_managed`，如 bda43a0 组合）做 inspection/全网核对 | POST inspection / 页面核对 | **502** / 页面记「未知」 | 绝不能判为一致；新 Hub 配 bda43a0 Agent+Helper 时页面变更本身不需新增权限，但采样不可用要如实记未知。status 只读发现仍可工作，与 inspection 分开记录 |
| 12 | Helper `allow_inspection:false` 或 Agent `enable_network_read:false` 时 inspection | POST inspection | **502**（Helper 拒）/ **502**（Agent 本机策略拒经 Hub 映射） | 逐个开关单独关、单独测，恢复后重测通过，证明前置链每一环都真实生效 |
| 13 | 前台巡检在单成员/未就绪网络启动 | 页面「定时巡检 · 仅当前页面」 | 启动按钮禁用（成员 <2）或首轮预览 `ready!=true` 即停止并提示星型计划未就绪，**零 inspection/snapshots 请求发出** | 用 §9 的计数方法证明零请求；有效双成员作正对照能正常跑 |
| 14 | apply 用旧 revision / 错误 digest | POST apply | **409** | 零副作用：runs 无新增、节点接口/Peer 未变 |
| 15 | apply 计划未就绪 | POST apply（revision/digest 与未就绪预览一致） | **502** `plan is not ready` | 与 #14 分开构造；不要把未就绪 apply 记成 422 |
| 16 | CR-02 离线交接复核小数秒边界 | `make ui-check`（含 `scripts/test-fabric-handoff.py`） | 退出 0 | 覆盖 UTC 小数、同秒倒序、跨年、恰好到期/略超时；确认摘要结构与非法输入拒绝不变。此项是本地回归，不占实机窗口，但 R7 证据包须含其退出码 |

前端 CR-01 浏览器复验（与 §9 同一浏览器会话顺带完成）：首轮预览未就绪提示、隐藏期间迟到预览/采样响应不复活巡检、有效前台正对照、后台启停（含 422/409/401 的页面提示文案与状态码对应）。

## 9. C2 浏览器证据步骤要点

C2 定义（`FABRIC-MONITORING-R1.1.md` + 补证单 `FABRIC-MONITORING-R1.1-C2.md`）：页面前台定时巡检首轮成功并排期后隐藏页面，返回后不自动恢复，第二轮时刻后 60 秒内无核对请求、无保存请求。旧基线 c53cc62 的定向补测已 PASS，**但旧验收不覆盖新代码**，R7 在 929e07d 上重做一轮完整证据。判定铁律：只有服务端日志只能证明「到达数」，不能证明浏览器没发起已取消请求；缺客户端发起记录时填「未知」/BLOCKED，不许因快照未增加填 0。

### 9.1 环境与参数

- 隔离 Hub（同版构建、真实前端、通知关、空库或已登记基线）+ 有效双成员星型网络（计划就绪、已 apply、预检全网核对 2/2 并保存预检快照作基线）。
- 前台巡检参数：间隔 **5 分钟**、总轮数 ≥2（页面可选 2/4/8/12）；先做 C1 正对照（保持前台可见自然跑完两轮、各一份新快照、第二轮在首轮保存完成后等满间隔才开始）——C1 不成立时 C2 因果结论保持未决。
- 记录浏览器版本、Hub/Agent/Helper 提交、网络 revision、全程 UTC 时间。

### 9.2 请求计数（双证，缺一不可）

- 客户端发起记录：包装 `fetch` + `XMLHttpRequest`（计数代理注入或 DevTools 网络记录），仅对两类目标 POST 记录发起时间、结果（状态/失败/取消/重试）与原始 `visibilitychange` 事件（`document.hidden`/`visibilityState`）；桩掉 Service Worker 防缓存外壳绕过计数。信标不转发 Hub、不带 Cookie/请求体/UUID。
- 代理到达记录：计数代理独立记录同两类 POST 的到达与响应时间。
- 两类请求模板：
  - `POST /api/admin/fabric/networks/:id/members/:uuid/inspection`
  - `POST /api/admin/fabric/networks/:id/snapshots`
- 排除历史列表 GET、后台计划、其他页面请求；首轮已发请求的迟到响应单独列。

### 9.3 时间线动作

1. 打开 Fabric 页选定网络，启动前台巡检；首轮完成（双成员 inspection 各 1 次 200 + snapshots 1 次 200、快照落库 samples 2/2）并显示下一轮排期——这是正对照，证明计数能抓到真实请求。
2. 切到另一标签页，确认原页发生 `visibilitychange` 且 `document.hidden=true`（只失去焦点不算隐藏；停止提示不能替代原始事件记录）。
3. 约 10 秒后返回原页，确认显示已停止、不自动恢复。
4. 保留原页不刷新、不手动操作，直到预定第二轮时刻再过 **60 秒**；截止后再留一个页面存活证据（如 pagehide 信标在截止之后），证明计数页面在截止时仍活着。
5. 服务端回读快照列表，确认只有预检 + 首轮两份、无新增落库（辅助证据，不替代请求计数）。

### 9.4 判定表（脱敏回传）

| 请求模板 | 第一轮实际发起数 | 隐藏至截止发起数 | 证据来源、覆盖时段与局限 |
|---|---:|---:|---|
| POST .../members/:uuid/inspection | 待填（预期 = 成员数） | 待填（预期 0） | 客户端信标 + 代理到达双证，覆盖注入起至截止后存活证据 |
| POST .../snapshots | 待填（预期 1） | 待填（预期 0） | 同上 |

PASS 条件：首轮正对照成立 + 连续客户端发起记录 + 隐藏/返回原始时间线 + 两行后段均为 0。任一缺失记 BLOCKED 并写明缺口；发现隐藏后新增请求则保留证据、停止该项、交排查。只回传脱敏表、时间与证据索引，不上传原始 HAR、请求体、Cookie、动态码、地址或 UUID。注意信标不带页面路径时，单个可见性事件的归属靠时间窗 + 浏览器观察对照，局限要写进报告（旧补测即如此）。

## 10. 清理与交付

按 `FABRIC-CLEANUP.md` 退出顺序执行，逐机逐 netns 填表，不能只报全局汇总：

1. 停页面巡检；测试 Hub 停用后台计划与通知，刷新记录 `remaining/running/next/until/queued`、在途记录与最后运行；已领取请求等终态或记未知，不重发。
2. 关外部临时入口，保留受控管理通道；停自动重启与隧道监督，确认 Agent/Helper 不会重建网络；异常退出先阻止自动恢复（Helper 重启会重放 committed 配置）再清理。
3. 每节点在原 netns 内对照创建记录与运行前基线逐项核对：接口/地址/WG（`ip link`、`ip address`、`wg show interfaces`）、策略规则（`ip -4/-6 rule show`）、路由表（`ip -4/-6 route show table all`）、nftables（`nft list tables`，含共享表内临时对象）、进程与通道、存储与授权。只回收可证明归属且获准的对象；归属冲突停下，禁止清空整张共享路由表/全部规则/整个防火墙。宿主 FORWARD 临时放行规则一并回收。
4. 撤销临时账号/授权/通道，回收容器、卷、镜像、构建文件；核对凭据、证书、测试 CA 与中转副本——共享存储限时副本须有实际删除或过期不可访问的确认时间，预定到期不算确认（R1.1 遗留项，R7 不许再欠）。
5. 监督进程停止后再查一次，跨过原重启间隔确认无复生；逐机比对基线，只保存脱敏差异与受限证据索引；无访问权限的机器/netns 标 BLOCKED。

交付格式（每机一行）：

| 机器别名 / 命名空间 | 对象类别 | 运行前 | 本轮新增 | 清理后差异 | 二次核对 UTC | 证据索引 / 责任人 | 状态 |
|---|---|---|---|---|---|---|---|
| 待填 | 待填 | — | — | — | — | — | NOT TESTED |

残留记 FAIL（修复后追加复核行、保留首次结果）；缺证据记待补，不把未确认写成已删除；未创建的资源注明不适用及依据；全部适用对象核对完且无未决项才可签 PASS。

## 附：与旧验收脚本的差异清单（防误用）

| 项 | 旧脚本（940abe8 时代） | R7（929e07d） |
|---|---|---|
| Helper `allow_inspection` | 无（默认关） | 必须 `true`，否则巡检全灭 |
| Agent `enable_network_read` | 未开 | 必须 `true`，否则 status/inspection 被本机拒 |
| Agent `disable_web_ssh` | 未处理 | 必须确认 `false`（监控示例为 true） |
| socket 组权限 | 单元 root:root 0750/0660 + Agent 非 root，未验证穿越 | §1.3 必查，推荐 Helper `Group=<Agent组>` |
| confirm_timeout_sec | 120 | 示例 60（10..300 合法，改须记录） |
| 成员删除 / rotate 同步登记 | 当时无删除路径、轮换不同步（§9.2/§9.3 缺陷） | 已有 DELETE members 与同步登记，R7 实测验证缺陷关闭 |
| 巡检/快照/告警/后台计划/暂停 | 不存在 | §7 全套 + §8 复验表 |
| 地址/UUID/密码路径 | 写死旧环境 | 全部换本轮隔离值，真实值不进报告 |
