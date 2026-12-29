# Agent 本地策略（M2）

Hub 的用户授权与 Agent 的本地策略必须同时允许一项操作。Agent 默认只开启监控，不开启文件、终端或命令；原 `disable_web_ssh` 仍是远程运维的总关闭开关，设为 `false` 不再自动开启能力。

## 本机配置

| JSON 字段 | 环境变量 | 默认值 / 说明 |
| --- | --- | --- |
| `enable_file_read` | `AGENT_ENABLE_FILE_READ` | `false`，目录列表、信息、搜索和下载 |
| `enable_file_write` | `AGENT_ENABLE_FILE_WRITE` | `false`，创建、修改、复制、移动、删除和上传 |
| `file_roots` | `AGENT_FILE_ROOTS` | 空；以分号分隔的绝对、已存在目录；禁止整个文件系统根目录 |
| `enable_terminal` | `AGENT_ENABLE_TERMINAL` | `false` |
| `enable_exec` | `AGENT_ENABLE_EXEC` | `false` |
| `enable_docker_read` | `AGENT_ENABLE_DOCKER_READ` | `false`，通过本机 Docker Unix socket 只读查询引擎、容器、详情、有限日志与指标 |
| `enable_docker_write` | `AGENT_ENABLE_DOCKER_WRITE` | `false`，仅允许受控容器启停/重启（`start`/`stop`/`restart`），禁止删除/exec/拉取 |
| `enable_network_read` | `AGENT_ENABLE_NETWORK_READ` | `false`，PierOps Fabric P7 只读发现现有 WireGuard 接口/Peer（不修改配置、不回传私钥或 PSK；仍受 `disable_web_ssh` 总开关约束） |
| `enable_network_write` | `AGENT_ENABLE_NETWORK_WRITE` | `false`，PierOps Fabric P8/P9 允许将已签名的受控接口/Peer/ACL 写入请求转发给本机独立 `pierops-net-helper`（仍受 `disable_web_ssh` 总开关与 helper 独立白名单双重约束） |
| `enable_network_key_rotate` | `AGENT_ENABLE_NETWORK_KEY_ROTATE` | `false`，PierOps Fabric P10 允许将已签名的本地 WireGuard 密钥轮换请求转发给 `pierops-net-helper`（仍受 `disable_web_ssh` 约束） |
| `fabric_helper_socket` | `AGENT_FABRIC_HELPER_SOCKET` | `/run/pierops/net-helper.sock`，本机 `pierops-net-helper` Unix socket 路径 |
| `docker_socket` | `AGENT_DOCKER_SOCKET` | `/var/run/docker.sock`，本机 Docker Engine Unix socket 路径 |
| `execution_user` | `AGENT_EXECUTION_USER` | 空；开启终端/命令必须指定已有非 root 用户 |
| `node_uuid` | `AGENT_NODE_UUID` | 空；开启运维能力必须填写 Hub 中该节点的 UUID |
| `hub_public_key` | `AGENT_HUB_PUBLIC_KEY` | 空；开启运维能力必须填写 Hub 固定的 Ed25519 公钥（`ed25519:<base64>`） |

配置加载沿用现有顺序：命令行默认值/参数 → 环境变量 → JSON 配置文件。能力设置只在启动时由本机加载，变更后重启 Agent；Hub 没有远程修改本地策略的入口。Agent 和 Hub 构建统一要求 Go 1.26 或更新兼容版本（2026-11-25 起，见开发日志 017）。

只读文件示例（替换端点和凭据；此文件应放在节点本机并限制读取权限，不提交 Git）：

```json
{
  "endpoint": "https://hub.example.invalid",
  "token": "REPLACE_ON_NODE",
  "node_uuid": "REPLACE_WITH_HUB_NODE_UUID",
  "hub_public_key": "ed25519:REPLACE_WITH_HUB_PUBLIC_KEY",
  "disable_auto_update": true,
  "enable_file_read": true,
  "file_roots": "/srv/pierops-workspace",
  "enable_file_write": false,
  "enable_terminal": false,
  "enable_exec": false,
  "enable_docker_read": false
}
```

允许目录需事先创建，且不应包含 Agent 配置、令牌、私钥或其他不应开放的文件。`/` 的列表和搜索映射到已配置的允许目录；其他文件请求必须使用允许目录下的绝对路径。

## 文件边界

所有远程文件访问（包括递归搜索/复制、原始 HTTP 流、上传分片和提交）使用启动时固定的 `os.Root` 目录句柄。路径匹配后，实际读写由句柄执行；不使用“检查符号链接后再按全局路径打开”的方式。允许内部相对符号链接；绝对符号链接和逃出根目录的链接不能读取或写入。实现依据：[Go 官方路径边界 API 说明](https://go.dev/blog/osroot)。

- 禁止删除、移动或替换允许目录本身；禁止跨两个允许目录直接移动，可分别复制和删除。
- 写入和下载针对普通文件，拒绝设备/FIFO；列表仍能展示目录和符号链接元数据。
- 上传 ID 只能包含字母、数字、横线和下划线，长度 1–128；不得通过分片文件名注入路径。
- 权限修改限制为 `0000–0777`；远程 `chown` 不开放。
- 复制保留普通权限，暂不保留源时间戳，以避免路径形式时间设置的符号链接竞争。

`os.Root` 是路径边界，不是容器或整个进程的沙箱。它不隔离硬链接、管理员配置的挂载点和网络。目录内容由节点管理员负责选择；文件读写仍以 Agent 进程身份执行。

## 终端与命令身份

Unix 节点必须指定非 root 执行用户。Agent 若以 root 启动，会在启动子进程前切换 UID、GID 和附加组；若以普通用户启动，只能选择自身。子进程工作目录是该用户主目录，环境仅包含基础 PATH、HOME、USER、终端和语言设置，不继承 Agent 令牌与连接配置。

终端和任意命令按该用户本身的系统权限执行，**不受文件管理允许目录限制**。若执行用户拥有 sudo、Docker socket、特权组或敏感文件权限，这些权限仍然存在。M2 不提供命令容器沙箱。Windows 暂不开启受控终端/命令，监控和文件目录边界可继续使用。

## 短期操作票据与重连

Hub 在授权后签发单次票据（票据版本 `2`），绑定节点 UUID、动作、方法、请求 ID、操作者、Agent 进程会话标识和完整参数摘要，有效期 90 秒。签名采用 **Ed25519**（带域分离前缀 `pierops-ticket-v2\x00`）：Hub 在数据库之外持有 PKCS#8 PEM 私钥（默认 `./data/pierops-ticket-ed25519.key`，权限 `0600`，可通过 `PIEROPS_TICKET_KEY_FILE` 指定独立路径），Agent 在本机配置中固定对应公钥（`hub_public_key` / `AGENT_HUB_PUBLIC_KEY` / `--hub-public-key`）。节点 token 仅用于上报与连接认证，不再作为票据密钥；即使 Hub 数据库中的节点 token 泄露，攻击者也无法伪造操作票据。公钥可从 Hub 启动日志或管理员接口 `GET /api/admin/access/signing-key` 获取。

- Agent 在 WS 和 POST pull 的统一接收入口验证 Ed25519 签名；无票据请求及旧版 v1 HMAC 票据一律拒绝。
- 票据缺失、版本不符、节点/动作/参数不符、过期、签名错误或公钥不匹配均拒绝；同一票据只能消费一次。未过期重放记录不因容量淘汰，达到容量时拒绝新操作。
- Agent 每次启动生成新的随机会话标识，签名票据必须匹配当前标识；重启后即使系统时钟回拨也拒绝旧票据，要求重新发起操作。这也阻止了重启后重放，但不会自动恢复旧命令/上传任务。
- Hub 和节点应同步系统时钟。票据允许最多 5 秒的未来时间偏差；启动时间边界不额外放宽；同一进程的有效期检查只前进不回退，避免缓存清理后因时钟回拨复活旧票据。
- Hub 只对报告 `control_policy.version=3`、匹配节点 UUID、匹配当前 Hub 公钥指纹 `key_id` 且开启对应能力的在线 Agent 派发运维操作；旧版 M2（`version=2`）及更早 Agent 仍可监控，但运维入口拒绝派发。
- 断线队列保留身份元数据于内存，发送前重新检查会话、节点授权、当前签名公钥和本地能力声明；撤权、Hub 轮换签名密钥或过期时移除待发操作。文件调用结束/超时/取消时移除其尚未派发的队列条目。
- 每次新 WS 连接清除旧能力声明，收到新报告后才恢复派发，避免旧 Agent 继承先前声明。

这是发起操作时的票据。已经开始的命令/文件流不因票据随后过期自动停止；运行中的终端由 M1 Hub 检查权限，断线后 Agent 沿用有限会话保留窗口。结果丢失不能据此证明操作未执行，应检查目标状态后再人工发起新操作。

## 升级与当前边界

先升级 Hub，再升级 Agent。旧节点会继续监控，但运维入口提示需 M2 支持；在 Agent 本机填写节点 UUID、允许目录和所需能力后重启。`disable_auto_update` 必须保持 `true`；本版禁止切换回上游 Agent，升级使用人工审查的 PierOps 构建。

已完成本地构建、协议票据、Agent 实际接收器及 Hub 授权/队列回归。真实 VPS、真实终端和 Linux 用户切换运行仍未验证；本轮不重建或发布 Hub Docker 镜像。受限账户完整运维界面和 M3 Docker 只读信息待继续开发。

## P10.4 mTLS 传输

选择 `auth_mode=mtls` 时从 `identity_dir` 固定活动身份，Hub endpoint 指向专用机器端口；`server_ca_cert` 只验证 HTTPS ServerAuth。该模式禁止旧 Token、自动发现和 TLS bypass，失败不降级。节点 UUID 与 Hub 票据公钥从已验证身份取得；显式本机配置若冲突则拒绝。远程文件允许目录不可与身份私钥目录交叠。mTLS 不替代 RBAC、Ed25519 票据、本地能力或 Net-helper 校验。

Hub P10.4 将 Legacy 收缩为监控/探测/迁移，敏感操作需已确认 mTLS 身份和新鲜能力声明。正式 Agent 全通道统一传输、约半生命周期自动换钥续期、候选 Generation/原子指针、六分钟后退役密钥副本清理和 owner Identity Center 已实现。续期不修改本地能力、执行身份或票据公钥；认证失败/过期不回退。正式进程临时环境已验证自动换钥、重连与签名文件调用，真实 VPS/安装器验收仍待安排。部署细节以 [MTLS.md](MTLS.md) 的实际状态为准。

## 2026-11-29 诊断脱敏

启动配置快照在 Agent 捕获时即过滤 Token、自动发现密钥、密码/私钥/会话及 URL 内凭证；Hub 在转发旧 Agent 响应前再次过滤。正常运行连接参数不变，公钥仅通过严格格式验证后展示。没有原始凭证 reveal 接口。Hub 单独升级可避免浏览器拿到旧回包原文，但要避免旧 Agent 在链路发送原始配置必须一起升级 Agent。mTLS 不携带 Legacy token，本轮没有改变 PKI/票据/本机策略/Net-helper 边界。

### E9 远程监控参数的限制

显式 Linux provisioning 活动模式只覆盖指标上报秒数与基础信息刷新分钟数。本地能力函数、执行用户、文件根及 Helper 票据检查没有接入 requested_capabilities，能力列表仍为预演交集。监控覆盖层到期/不可验证时退回本次启动的本地监控参数，不删除接受版本；此失效策略仅适用于这两个监控参数，不能推广为将来安全权限类型的默认策略。

E10 活动报告只描述已接受/活动监控版本及实际参数选择，不作为后续票据、RBAC、Helper 或风险审批依据。Hub 签名有效仍不足以扩大本地能力。相同状态心跳限频，候选 ACK 成功后按版本缓存发送结果；断网/失败不清除水位或重新信任公钥。

## 2026-12-01 · 配置信任/恢复与本机权限

新增离线信任 generation/active-overlap-retired-revoked 生命周期不修改本机能力、执行身份、文件根、Helper socket 或 PKI/TLS/WireGuard 私钥。普通配置私钥不能授权信任变更，普通远程 proposal 没有修改信任文件的字段；本地 config-trust 必须停止进程、确认既有 UUID/摘要/理由/旧 generation，并以独立 Fence 保护 trust.json，实际票据/TLS/CA 公钥用途冲突拒绝。

跨退役/撤销键只能验证被独立授权的精确历史，不能仅凭 issued_at 信任未知旧签名。分页同步中间条目只作证据，最终候选完整验证后才允许原 Activate 流程应用两个监控参数；同步/人工放弃进度不降低 accepted/active/trust 水位。过期/不可验证/已撤销覆盖回本次启动的本机基础参数；仍保存水位，不能推广为安全权限的宽松失效策略。

本机能力 mask/基础参数仅供 owner 预演与观察，可能陈旧，不是授权清单。requested_capabilities 不启用实际能力；上游有效签名、已接受候选、自报 active 或可用 mTLS 均不足以通过 RBAC/操作票据/本地策略/Net-helper。ApplyMonitoring=false 的本次进程即使保留旧 active.json，也报告 apply_disabled 和实际基础参数，避免旧耐久记录冒充当前覆盖。

人工工具只读诊断、向前完成及审计式放弃非接受进度均限原私有配置域；没有 force-reset/删除身份/扩大文件根的升级路径。无 Fence 的旧候选状态不能直接获取新信任/受保护恢复能力，须负责人基于可信证据另行迁移。

## RC1.1 执行账户预检

命令与终端开启时，Agent 在连接前检查执行用户主目录是可见的绝对目录，实际执行时重查。Linux 交互终端还要求本地 /etc/passwd 中有唯一且名称、UID、主 GID、主目录一致的记录，登录 Shell 须为绝对路径、存在且带执行位，拒绝 nologin、false 和解析到它们的链接。仅由目录服务提供、没有本地记录的 Linux 账号无法开启终端。命令使用独立执行路径，禁用登录 Shell 不能替代关闭 command.exec。

升级前在服务的挂载和权限环境核查主目录、目录遍历权限及 Shell。ProtectHome 可能隐藏主目录。检查通过不保证切换身份后具备实际权限，仍需在隔离环境验证。不要为通过检查授予 root、放宽主目录或修改无关系统账户。MOTD 分别显示服务账号和配置的命令/终端账号，最终执行身份以受控会话中的身份查询为准。
