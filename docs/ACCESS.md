# M1 用户、节点与动作授权

## 网页登录与复验

管理登录页、首页登录弹窗和受限页面登录弹窗均在首次提交前显示动态码输入框。未开启双因素认证时留空。开启时用验证器生成的当前动态码与用户名、密码一起提交。输错后动态码会清空。Hub 对密码错误、缺码和错码统一返回 401，登录前不公开账户的双因素状态。登录动态码通过 JSON 正文 `2fa_code` 发送，敏感操作另按原策略验证。请勿把注册 Grant 或节点 Token 填进登录表单。

- 首次构建使用固定上游源码，`scripts/brand-frontend.mjs` 调用 `frontend-login.mjs` 适配三处表单及五种语言。上游变更导致识别失败时应复核表单并更新适配器。
- 开发回归在独立检出完成 `make frontend` 后执行。为测试副本的父目录临时安装 `playwright-core`（本次 1.66.1），将 `CHROME_BIN` 指向本机 Chrome 可执行文件，运行 `node scripts/test-login-browser.mjs`。测试使用真实组件和模拟响应，全程不需要真实账户。后端另在 hub 目录运行 `GOWORK=off go test -race -count=1 ./web/api/public ./web/router`。
- 实机复验需使用修复后的新提交和重建的主题。经[网关](../deploy/gateway/README.md)核对无 Basic 弹窗、无额外 Authorization、普通账户留空能登录、双因素账户漏填或错误时没有新会话、正确时能进入后台。登出后再查受限接口，核对旧会话失效。只记录状态码与脱敏判定，不留凭据、Cookie 或原始请求体。

### 会话接口变更（Clarity 第一轮）

- 登录成功保持 HTTP 200 和 success，data 为空对象。浏览器使用同源 Cookie，脚本使用 Cookie jar，不再从正文提取会话。登录和退出均禁止缓存。HTTPS 下检查 Secure、HttpOnly 与 SameSite=Lax。退出成功后服务端旧会话失效。
- 管理员会话列表和 RPC 的 current、data[].session 是非登录用的管理标识。撤销单条会话时原样回传列表标识，旧标签页须先刷新。真实 Cookie 不再作为删除参数。标识仅用于同一会话的比较与撤销，仍需 owner 管理权限。无需改表或统一注销旧用户。
- 仓库脚本及本地上游源码未发现依赖登录正文令牌的调用方。外部客户端需自行切换。终端握手调整属于下一轮。

## 公开监控数据边界（Clarity 第一轮）

公开视图与管理视图分开。站点是否私有仍由原站点访问控制决定。进入公开监控接口后，访客、临时分享、已登录用户和 owner 看同一个公开集合。管理员要看隐藏节点，请用有授权的管理端点，例如 `GET /api/admin/dashboard/summary`。本次不新增私有历史查询接口。

| 入口 | 返回范围 |
|---|---|
| `/api/nodes`、`common:getNodes` | 仅数据库中当前存在、UUID 非空、未隐藏的节点。按列读取展示字段，不读取地址、令牌、内部备注、版本或计费数据。旧 common 接口不再提供掩码地址。展示名、分组、标签和公开备注仍会公开，应只填可公开内容。 |
| `/api/clients`、`/api/recent/:uuid`、最新和近期状态 RPC | 先核对可见节点，排除删除后仍驻留的上报。实时及近期报告不含控制策略、自由消息和内部方法。公开页不再将 CPU 0 修正为 0.01。 |
| `/api/task/ping`、`/api/records/ping`、`common:getRecords` 和相关 public RPC | 任务至少有一个当前公开来源才显示。使用 Probe #编号作为公开别名，不返回配置名和目标。历史样本须同时匹配当前任务与当前来源，过滤在汇总、分位数、丢包率和条数统计之前。原任务调整后，旧来源的历史不再出现在公开页。 |
| `/api/records/load`、公开指标查询、拨测统计 | 拒绝或忽略未知、隐藏及已删除的实体。公开指标只查内置集合，拨测时序核对来源和任务，设备标签限设备索引和名称。原生指标、设备名称等展示内容应按公开信息管理。 |
| 私有站点的长连接 | 节点 WS 每次读取都核对站点配置和当前访问凭据。RPC WS 重新验证用户会话、API Key 或临时分享状态。用户退出、角色禁用或分享过期后，旧连接不能继续凭握手时的身份读取。 |

当前沿用节点 hidden 标志和现有公开展示约定，未提供按字段配置或自定义拨测别名。公开页不替代授权的私有监控，历史数据只按当前关联过滤，不证明过去某一时刻的网络归属或路径。

## 账户角色与兼容

已有账户在数据库迁移时获得 `owner` 角色，安装时创建的首个账户也为 owner。owner 可以管理平台和所有节点。受限账户只能由 owner 创建，初始授权必须明确列出节点与动作；空授权不会获得节点操作能力。

| 角色 | 可授予的动作 |
| --- | --- |
| owner | 平台管理与全部节点操作；不通过受限账户 API 修改 owner |
| operator | 下表全部节点动作 |
| viewer | `node.read`、`file.read`、`command.read`、`docker.read`、`network.read` |
| disabled | 拒绝所有运维操作，删除已有登录会话 |

| 动作 | 范围 |
| --- | --- |
| node.read | 查看指定节点的管理信息，隐藏 Agent token 和私人备注 |
| terminal.open | 打开或恢复该节点终端 |
| file.read | 文件列表、根目录、元信息、搜索、下载及短期预览 |
| file.write | 上传、创建目录、删除、移动、复制、权限和所有者修改 |
| command.exec | 在指定节点运行命令 |
| command.read | 读取指定节点的单项命令结果 |
| docker.read | 查看引擎、容器列表与详情、有限日志和指标。管理页还需同一节点的 node.read 来列出目标 |
| docker.write | 经确认启动、停止或重启容器 |
| network.read | 查看授权节点的 Fabric 网络状态 |
| network.interface.write、network.peer.write、network.acl.write、network.key.rotate | 分别控制接口、Peer、ACL 和密钥轮换。平台管理仍有独立门禁，详见 [Fabric](FABRIC.md) |

节点和动作都使用精确匹配，不支持 `*`。查看完整任务列表、任务的跨节点聚合结果、Agent token、平台设置、主题、插件、备份与恢复等操作限 owner。

上游单一全局 API Key 继续作为 owner 凭据；本阶段没有提供受限 API Key。可信的进程内调用使用显式 internal 主体。插件具有 Hub 进程权限，只有 owner 可以安装和管理插件。

## 统一入口

- `hub/internal/access` 在每次操作时重新读取会话有效期、账户角色及节点授权；不依赖 WebSocket 握手时的缓存权限。
- REST 的管理路由默认要求 owner，运维路由在 handler 中检查具体动作。直接 JSON-RPC、批量 JSON-RPC 与 WebSocket 使用同一授权服务。
- 多节点命令先检查全部目标；任何一个目标无权访问时不创建任务、不发送命令。
- 终端的每次输入会重新检查权限；空闲终端每五秒检查一次，权限撤销、会话到期或 API Key 更换后关闭连接。
- 上传续传绑定用户及节点；旧版本未记录上传所有者的续传状态不能继续使用，需重新上传。
- 文件预览令牌绑定原始身份与文件路径，下载时重新校验授权，权限撤销后令牌失效。

公开监控接口仍遵循原来的公开/私有站点配置；节点授权限制运维管理能力。受限用户经公开接口不能取得 Agent token、私人备注或未公开节点的管理员视图。已经开始的单次文件流不会在中途撤销，下一次分片或新请求会重新检查；后续 M2 将增加操作票据与 Agent 本地限制。

## 管理 API

owner 登录后可访问 `/api/admin/access/ui`，使用账户授权管理页创建受限账户、按节点勾选动作、替换策略和查看最近授权审计。该页面直接嵌入 Hub，不依赖上游 Web UI 的新增构建改动；受限用户不能访问管理页或脚本。

使用已有的登录 cookie 或 owner API Key 认证。REST 响应沿用 `{status,data}` 格式，权限拒绝返回 403。直接 RPC 通过 `/api/rpc2`，权限拒绝错误码为 `-32041`。创建用户与修改策略沿用已有的敏感操作 2FA 要求。

| REST | RPC 方法 | 参数 |
| --- | --- | --- |
| GET /api/admin/access/self | admin:accessGetSelf | 当前账户，无需参数 |
| GET /api/admin/access/users | admin:accessListUsers | 返回 UUID、用户名和角色，不包含凭据 |
| POST /api/admin/access/users | admin:accessCreateUser | username、password、role、grants |
| GET /api/admin/access/users/:uuid | admin:accessGetPolicy | uuid，返回 version |
| PUT /api/admin/access/users/:uuid | admin:accessSetPolicy | uuid、role、grants、expected_version，按版本替换完整策略 |
| POST /api/admin/access/audit | admin:accessGetAudit | limit（默认100，上限200）、before（游标ID） |

创建受限账户示例参数（密码为示例占位，实际请求使用自行设置的密码）：

```json
{
  "username": "ops-viewer",
  "password": "replace-with-your-password",
  "role": "viewer",
  "grants": [
    {"client_uuid": "替换为节点UUID", "action": "node.read"},
    {"client_uuid": "替换为节点UUID", "action": "file.read"}
  ]
}
```

新增受限账户密码采用 Argon2id（64MiB、t=3、p=1，独立随机盐），长度仍为 12–72 字节；安装、管理改密和 CLI 重置也统一使用此格式。已有上游 SHA-256/bcrypt 在正确登录后透明迁移，改密会撤销该用户已有会话。现有 Komari 运维页面尚未按受限角色重新组织所有菜单，owner 使用独立授权管理页，受限账户可通过已授权的 API 操作节点。

## 审计语义与验证范围

`operation_audits` 记录主体、动作、节点、授权或拒绝、原因与时间。策略变更与新策略快照在同一数据库事务中保存。授权尝试记录失败会阻止派发操作。审计中不保存密码、token、命令正文、文件路径或原始请求；`allowed` 表示授权通过，不表示 Agent 已执行成功。

本地使用临时 SQLite 数据库及测试服务验证跨节点拒绝、读写角色分离、会话过期、API Key 轮换、策略替换原子性、批量命令预检查、位置参数解码、REST/RPC/WS 入口及预览令牌撤销。真实 VPS 与 Agent 的运行验收由用户暂缓；本阶段不据此宣称生产验证完成。

## 2026-11-29 审计修复后的二次验证矩阵

以下“需要”指使用已启用 2FA 的用户会话；API Key 延续 owner 凭据策略，不要求 TOTP。未启用 2FA 的账户不因本轮自动启用。RBAC、节点动作和 Agent 本地能力始终单独验证。

| 动作 | 二次验证 |
| --- | --- |
| 命令、创建终端、授权管理、Enrollment/Identity/Fabric 写操作 | 需要，保留已有校验 |
| SQL 读写、节点令牌/启动配置、会话/全局设置/插件配置读取 | 需要 |
| 节点增删改/排序、全局设置/OIDC 修改、版本切换请求、插件启停/配置/删除 | 需要；版本切换仍硬拒绝 |
| 文件上传、创建/删除/移动/复制/改权限/改属主 RPC；Docker 启停/重启 | 需要；原确认、本地权限及不支持的动作限制保留 |
| 主题切换 | 需要，POST |
| 登出 | 不需要，POST 与浏览器来源校验 |
| 普通授权内只读文件/节点/Docker 视图 | 不因本轮新增二次验证 |

敏感 RPC 列表由 `hub/web/rpc/jsonrpc/admin.sensitive.go` 集中声明，REST 桥、HTTP RPC、每条 WS 消息共用，既有敏感注册继续有效。验证码推荐 X-2FA-Code 请求头；保留旧 query/body 兼容，但不要在日志中记录验证码。没有实现全局 TOTP 时间步消费账本。Fabric 平台编排/ACL 管理保持 owner 限制，已有节点网络动作授权不等同委派全部编排入口。

完整处理及未关闭事项见 [审计响应](audit/2026-11-29-security-audit-response.md)。

## 2026-11-30 配置发布适配器

显式注入的 `/api/admin/config/nodes/:uuid/publish` 使用现有 `hub.manage` owner 门、用户会话、同源 JSON 与敏感二次验证；不支持 API Key 替代人类发布，Actor 只能来自认证会话。读取 current 也限定 owner 用户会话。两者还独立检查目标登记证书、PKI/撤销及 mtls_only 模式。机器 `/api/agent/config` 只从真实受跟踪 mTLS 上下文确定目标，在读存储时再次校验身份。

默认 Hub 启动不注入配置服务，接口保持不可用；没有新增可授予 operator/viewer 的 config 权限或 RPC 旁路。签名配置不是单次操作票据，也不能扩大 Agent 本地能力。正式密钥装载、信任固定、Agent 接受水位和自动应用另行实现，见 [PROVISIONING](PROVISIONING.md)。


### 2026-11-30 配置有界补版

机器 Router 新增 `GET /api/agent/config/sync`，沿用受跟踪 mTLS 与 WithIdentity，目标不可自报。只接收单个规范十进制 `X-PierOps-Config-Revision`，拒绝 query、非空正文及 Legacy Authorization；默认未注入配置服务时 503，限额沿用既有 Handler。最多 16 个后继及一个 anchor，缺版或水位冲突拒绝，冻结/pending 无法补版。不新增管理发布权限、RPC 旁路或远端“已应用”声明。


### 2026-11-30 配置候选 ACK 与回执

`POST /api/agent/config/ack` 仅机器 mTLS 入口，4 KiB/10 秒实际读取上限，真实证书身份/模式/撤销 gate 下核对已发布摘要，拒绝自报节点与 applied。`GET /api/admin/config/nodes/:uuid/receipt` 只允许 owner 用户会话，经目标身份 gate 返回发布/回执版本，不接收 query 或 API Key。未显式注入 Store 时禁用；ACK 不是执行权限或远程证明。

## 个人账号双重验证 · 2026-12-17

在可信 HTTPS 下打开总览 → 账号安全。使用本地密码重新验证，在验证器中添加 PierOps 条目后填入六位动态码。先确认团队有受控恢复途径并保管验证器备份。本期没有恢复码或普通用户自助解绑，纯 SSO 且无本地密码的账号不可用该绑定流程。绑定不改变 RBAC，不强制注销其他会话，也未改变 API Key 的其他权限。

- 以下路径均以 /api/admin/2fa 为前缀。仅本人有效浏览器会话可用，拒绝 API Key、查询参数。GET /status 仅返回用户名和启用状态。
- POST /generate 接收 JSON password，返回不可缓存的 PNG 和 X-Binding-ID。旧 GET 和 2fa_secret Cookie 流程已移除，旧调用方须同步升级。不要在日志里记录请求体、响应图片或验证头。
- POST /enable 使用 X-Binding-ID 与 X-2FA-Code，POST /cancel 仅用 X-Binding-ID。请求使用 application/json 和同源保护。二维码有效期五分钟，五次错误后失效，同一用户重新生成会替换旧请求。关闭时尽力取消，未成功取消的请求按时失效。待绑定信息仅存在单进程内存，重启需重试，多实例须保持会话粘性。
- 绑定与审计同事务。账号禁用、密码变化、已有绑定均拒绝写入。POST /disable 仍限 owner 本人会话，必须有当前 X-2FA-Code。以上约束优先于上节其他敏感接口的兼容说明。

验收时先使用隔离的 operator 账号，确认无权访问全局编排和解绑。绑定后用新会话测试密码登录缺码、错码、正确码。仅授权单个测试节点的 network.key.rotate 后，以该账号从 API 测试缺码与错码均返回 401，核对未派发且版本不动，再正确提交一次并按 Fabric 指南恢复。未授权节点仍须 403。浏览器编排弹窗另用隔离 owner 验收。不要修改生产 owner 的安全设置。

## RC1 · 操作结果与授权分开解读

文件、Docker 和 Fabric 的已签名请求进入转发后，按动作、节点和操作名记录本次等待的结果。授权记录 allowed 仍只表示授权通过，准备票据前失败可能只有授权记录。事件中的 op 来自协议允许列表，省略路径、容器名、参数、返回内容和原始错误。上传、下载的结果按各个 Agent 操作解释，不能代替最终文件摘要核对。

| outcome 与 state | 含义 |
|---|---|
| ok / agent_ok | 收到对应节点的肯定答复及有效 JSON，仍需核对实际业务状态 |
| error / not_dispatched | 派发未成功，含派发前请求已取消 |
| error / negative_reply 或 invalid_reply | Agent 返回错误或无法解析的成功结果 |
| error 或 timeout / unconfirmed | 派发后失去确认，含取消、撤权或超时。不得自动重试写入，先复查目标状态 |

派发前授权审计失败阻止派发。派发后若结果审计写入失败，Hub 记录固定错误日志，不重发远端操作；出现该日志应暂停验收、核对目标状态与数据库。数据库和节点之间没有分布式事务。

终端录制无法启动时关闭当前连接对。写入故障终止本次转发，写入、同步或文件关闭失败时尝试将会话标为 failed。正常输出达到限额仍按 truncated 标识，录制不含原始键盘事件。数据库不可写时必须另行核对审计缺口。

## RC1.1 文件访问拒绝

Agent 的 v2 文件接口用固定文本表示路径超出允许根或不符合绝对路径策略。Hub 只识别精确的策略回执，下载及预览在开始传输前返回 HTTP 403，文件 RPC 返回 PermissionDenied。流已开始时不能重写状态或追加 JSON。未知传输故障仍按 502 处理，单纯文件名含策略文字不能触发 403。传输失败响应与 Gin 错误列表仅保留固定描述。

复验时在专用根内、根外各放一个无敏感标记文件。授权同一测试账户先下载根内文件并核对摘要，再请求根外文件。检查拒绝状态、无文件内容、无路径回显及无分块重试。保留未授权用户的拒绝对照。不要为通过测试扩大允许根。

## 浏览器终端握手（Clarity 第二轮）

新旧登录入口都应重建主题后再使用。浏览器终端只接受同源、有效的用户会话，API Key 不能创建或接管浏览器终端。Agent 端的机器认证入口不变。

1. 首次连接向 `/api/admin/client/:uuid/terminal/prepare` 发送同源 POST，空请求体、无查询参数。启用了双因素时通过 `X-2FA-Code` 提交本次验证码。响应 `data.prepare_id` 和 `data.expires_at` 仅供本次连接，不持久化。401 重新验证，403 检查会话和授权，409 检查节点控制能力，429 等待已有准备记录过期。
2. 30 秒内升级 `/api/admin/client/:uuid/terminal?prepare_id=…`。编号绑定用户、会话、节点和双因素绑定状态，原子消费后即使后续检查失败也须重新准备。每用户最多 16 条，全 Hub 最多 1024 条，进程重启后失效。多实例需同一实例处理准备与连接。握手时仍核对权限、机器控制条件并经原 Ed25519 票据派发。
3. 收到服务端 request_id 后，掉线仅使用 `?request_id=…` 在同一登录会话重连，不发送 OTP、不跨设备接管。更换登录会话或绑定因子后重新建连。拒绝未知、重复、混用参数和旧式 URL 验证码。代理日志不要记录查询串和敏感请求头。

主题接入由 scripts/frontend-terminal.mjs 在构建时适配。旧主题直连不再兼容，升级前应同时准备匹配的前后端版本。该接口不会启用 Agent 未开放的终端权限。

## 工作台权限与节点可用性（Clarity 第二轮）

浏览器使用当前会话读取。管理页的静态资源可加载不代表操作获准。登录用户有 dashboard、account 入口。owner 可管理账户、审计、身份、注册与设置，拥有全部节点动作。operator 逐节点逐动作授权，viewer 仅接受下表中的读取动作，disabled 无权读取工作台。角色降级时按现角色过滤残留授权。API Key 不提供浏览器终端入口。

| 同一节点的授权 | viewer 可授 | 对应入口和限制 |
|---|---|---|
| `node.read` | 是 | monitoring，允许摘要中的系统、资源、采样时间与版本。无终端或其他专项权限 |
| `command.read` | 是 | 读取获准的命令结果，单独授予不显示执行入口 |
| `command.exec` | 否 | ops 执行命令，不隐含结果读取 |
| `file.read` / `file.write` | 仅前者 | ops 文件浏览需要读，修改另需写 |
| `docker.read` / `docker.write` | 仅前者 | docker 选择容器需要读，启停另需写 |
| `terminal.open` | 否 | terminal 选取目标，另需一次性握手 |
| `network.read` | 是 | fabric 查看获准节点，不能读取全网计划、快照、巡检与告警 |
| `network.interface.write` / `network.key.rotate` | 否 | 分别约束接口写入与换钥，仍检查对应流程的前置条件 |
| `network.peer.write` / `network.acl.write` | 否 | 单项授权不会开放 owner 的网络编排路由 |

- `GET /api/admin/access/capabilities` 返回当前角色、模块和可见节点。非 owner 仅见至少有一个有效授权的节点。每项含 UUID、名称、在线状态、入口 modules、授权 actions，及上报能力与授权的交集 capabilities（空时可省略）。无硬件、监控或签名密钥信息。在线按当前连接或有效心跳计算。
- 加 `?node=<UUID>` 只返回该节点及其 readiness。节点不存在和无权查看均返回 404，空值、重复或多余参数返回 400。generated_at 表示 Hub 汇总时间。总览按需查询，不向节点发起探测或签票。
- `ready` 表示查询时机器身份、策略版本、节点绑定、密钥及声明能力符合控制条件。`offline`、`identity_unavailable`、`signing_unavailable`、`policy_unknown`、`policy_incompatible`、`key_mismatch`、`not_advertised` 分别表示离线、身份不可用、签名不可用、缺少策略、策略不兼容、密钥不匹配和未声明能力。`hub_read`、`network_workflow`、`owner_required` 分别指 Hub 数据读取、须走网络编排流程及需要 owner。实际操作还会复核会话、权限、必要的二次验证、签票及 Agent 本地限制。快照不能作为凭据，也不能证明执行成功。
- `GET /api/admin/dashboard/summary` 复用上述节点范围，计数仅覆盖可见节点。无 `node.read` 时省略监控字段，前端不能用零值代替。策略版本、密钥标识和匹配计数仅 owner 可见。切换账号或授权变更后重新获取，勿跨会话缓存。

## 私有监控与历史查询（Clarity 第三轮）

只用于登录后的工作台。独立于公开状态页，隐藏节点也须显式满足 `node.read`（owner 默认有权）。仅有文件、终端、Docker 或 Fabric 权限不能读监控。不会触发临时测通、签发操作票据或向 Agent 下发命令。

1. 从工作台选择有 monitoring 入口的节点。`GET /api/admin/monitoring/probes/:uuid` 仅返回该来源当前获配的任务 ID 和协议。每页最多 100 项，`next_after` 大于零时使用 `?after=<next_after>`。无目标、内部名称或其他来源列表。
2. `POST /api/admin/monitoring/query` 提交 JSON。以下为脱敏示例。普通指标和任务至少选一类。跨节点批量查询以实际分配关系为准。任一节点不可见或不存在、任一任务未分配给任何所选节点时整批拒绝。不会静默丢弃无权节点。

```json
{"entity_ids":["demo-a"],"metric_keys":["cpu.usage"],"task_ids":[7],"start":"2026-12-01T00:00:00Z","end":"2026-12-01T00:10:00Z","max_points":20}
```

```json
{"status":"success","data":{"start":"2026-12-01T00:00:00Z","end":"2026-12-01T00:10:00Z","generated_at":"2026-12-01T00:11:00Z","interval_ms":60000,"series":[
  {"entity_id":"demo-a","metric_key":"cpu.usage","unit":"%","count":0,"reason":"no_samples","points":[]},
  {"entity_id":"demo-a","metric_key":"ping.latency_ms","unit":"ms","task_id":7,"current_protocol":"tcp","count":2,"points":[
    {"bucket":"2026-12-01T00:03:00Z","count":1,"value":0,"loss":0},
    {"bucket":"2026-12-01T00:04:00Z","count":1,"value":null,"loss":100,"reason":"all_failed"}
  ]}
]}}
```

- 请求体上限 16 KiB，1–16 个来源、最多 8 个任务，列表不重复。时间为 RFC3339，跨度不超过 31 天。每序列 max_points 必填 2–1000，来源数 ×（指标数 + 任务数）× max_points 不超过 10000。指标允许 cpu.usage、gpu.usage、memory.used、swap.used、load.average、disk.used、net.in.rate、net.out.rate、net.total.up、net.total.down、traffic.up、traffic.down、process.count、connections.tcp、connections.udp。探测按 task_ids 查，不能以通用指标绕过任务范围。
- 按 entity_id、metric_key、task_id 分组。bucket 是 UTC 聚合桶起点，边界按存储分辨率对齐，可早于请求起点。count 为样本数，普通指标为桶均值。不可把空桶补零。loss 是百分比，loss_approximate 为 true 时仅为推断。部分失败无法可靠还原均值时显示 mixed_failures，缺失配对丢包且正负样本混合时 mixed_unknown_loss，均保留空值。
- current_protocol 是当前配置。存量记录仅有来源、任务 ID 和 Hub 接收时间，无历史目标及探测配置版本。通过任务编辑修改协议、目标或来源列表后，按 history_after 排除变更前及横跨边界的桶。被截断且无可用样本时为 history_boundary。不会删除旧数据。升级前的编辑、在途旧上报和直接数据库变更无法追溯，不能用作历史目标归属证明。需要独立审计的目标请创建新任务 ID。
- 400 参数或预算错误，401 会话失效，403 范围不可用，503 指标库不可用或查询失败。响应 private, no-store。按账号、节点、任务和时间窗隔离内存状态，切换或撤权后清空、取消旧请求并丢弃迟到响应。错误时不回退到公开数据。

## 授权策略并发编辑（Clarity 第三轮）

仅 owner 管理受限账户。以策略详情返回的 role、grants 和 version 为同一份快照，不能用账户列表里的旧角色拼装新草案。以下为脱敏示例。

`GET /api/admin/access/users/demo-user` 返回的 data 对象

```json
{"user":{"uuid":"demo-user","username":"demo","access_role":"viewer"},"grants":[{"client_uuid":"demo-a","action":"node.read"}],"version":3}
```

`PUT /api/admin/access/users/demo-user` 提交完整替换，已启用的二次验证仍通过 X-2FA-Code 提交。

```json
{"role":"viewer","grants":[{"client_uuid":"demo-a","action":"node.read"},{"client_uuid":"demo-a","action":"file.read"}],"expected_version":3}
```

| 情况 | REST | 直连 RPC 与前端处理 |
|---|---|---|
| 成功 | 200，data.version 为 4 | admin:accessSetPolicy 的 params 另带 uuid，成功取 result.version。刷新详情 |
| 缺少版本或参数非法 | 400 | InvalidParams，先读 admin:accessGetPolicy，不猜默认值 |
| 策略已被更新 | 409 | AlreadyExists（-32045），停止提交。重新读取、人工核对差异后再保存 |
| 会话或权限不足 | 401 / 403 | 不重放写请求，按登录、敏感操作与权限上下文处理 |

版本按账户独立计数，已有账户迁移及新账户均从 1 开始。旧写入方须升级。角色、授权集合、版本递增、停用时撤销会话及变更审计同事务提交。授权尝试审计仍独立记录。混用不支持版本控制的旧 Hub 写入方无法保证并发保护。切换用户、刷新或退出时废弃旧草案与验证码，禁止跨账户或跨会话复用。网络超时也须重读确认，切勿把新版本号直接覆盖到旧草案后自动重试。
