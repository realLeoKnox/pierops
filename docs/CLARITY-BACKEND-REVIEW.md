# Clarity 前后端能力对照与开发计划

2026-12-31 · 静态审查 · 供 Hub、Agent 和后续前端开发者共同使用

> **第四轮交接 · 2027-01-01**　接手前端请先读 [Clarity 前端开发交接指南](CLARITY-FRONTEND.md)。运行时候选固定在 0964f77，下方为初始差距分析及阶段记录。历史建议不能当作当前 API 契约。

**建议先修会话与公开数据边界，再接入 Clarity。** 首版可以利用现有节点概览、文件、Docker 容器、机器身份、审计和 Fabric 的大部分接口。首版不必为设计稿中的每个按钮开发后端。先让每个可见数据有来源，每次写入有明确的授权、目标和结果，未支持的入口不出现在正式导航中。

| 对照对象 | 固定版本与使用方法 |
|---|---|
| 设计 | [main · 94136b3](https://github.com/realLeoKnox/pierops/tree/94136b372a0aa651555ca97e5c6b51cf01ef6a95/docs/design/clarity) 的 19 个 HTML 文件、模块说明及 Fabric 画布源码。自 c7e7e9f 起新增的 9 个提交仅涉及 docs/design。 |
| 实现 | [开发分支 · 150ecfe](https://github.com/realLeoKnox/pierops/tree/150ecfed8283ca6b28b4419f8731832d2dcad4cc) 的 Hub、Agent、协议及构建脚本。与 RC1.1 候选 dcccca4 的差异仅在文档。本文相对链接指向开发分支文件。 |
| 判断方式 | 逐页核对按钮、字段与模拟行为，追踪 REST、JSON-RPC、WebSocket、授权和对应处理逻辑。下文“缺”指未找到满足该语义的产品接口。“可接”仍受运行配置和权限约束。没有启动原型、构建、测试或现场验收。 |

设计与实现分居两条分支。前端开发应固定上述两份输入，先在开发分支接入，避免按 main 上的旧接口开发。新代码一旦进入候选，须重记源码版本和验证范围。

> **第一轮更新**　下文保留 150ecfe 的审查快照。登录会话和公开可见性已在开发分支调整，行为与兼容变化见[会话和公开数据边界](ACCESS.md)及 DEVLOG 171–172。

> **第二轮更新**　开发分支已实现同会话终端 prepare、按节点授权的工作台与单节点可用性说明。接口和角色矩阵见 [ACCESS](ACCESS.md)，验证范围见 DEVLOG 173–174。以下差距和建议保留审查时点的语境。

> **第三轮更新**　开发分支已增加按来源授权的探测列表与私有历史查询，并为授权策略的 REST、RPC 和内嵌管理页加入版本检查。请求样例、错误处理、存储粒度与历史归属限制见 [ACCESS](ACCESS.md)，回归范围见 DEVLOG 175–176。Clarity 正式页面接入和实机复验仍待后续安排。

## 1. 在接入前处理的四个问题

### A1 · 登录与终端的凭据传递

- [登录处理](../hub/web/api/public/login.go) 一次接收 JSON 的 `username`、`password`、可选 `2fa_code`。密码错误、缺码和错码均返回 401。成功时既设置 HttpOnly Cookie，也把同一会话值放入 JSON 的 `data.set-cookie.session_token`。[旧回归](../hub/web/api/public/login_test.go)明确断言该字段。前端脚本可读到这份副本，响应采集也可能留存它。这里没有认定已发生泄露。
- 先盘点上游 UI、脚本和第三方调用方，迁移到只使用 Cookie。保持登录成功状态和必要的非敏感字段，删除正文令牌并将旧断言改为正文无令牌，保留 [Cookie 安全断言](../hub/web/api/public/login_security_test.go)。禁止把令牌写入前端存储或调试日志。Clarity 双栏可保留，默认单次提交并允许展开验证码。不要根据 401 判断密码已通过，也不新增账户探测接口。
- [终端握手](../hub/web/api/terminal/request.go)首次连接调用[敏感操作验证](../hub/web/api/AuthSensitive.go)，后者兼容查询串 OTP。本地未跟踪的上游副本 `frontend/src/pages/terminal/TerminalSession.tsx` 也有查询串传码逻辑，仅作兼容排查线索，不能代表已部署包。浏览器原生 WebSocket 无法像普通 fetch 一样设置自定义 OTP 请求头。
- 建议增加 **POST /api/admin/client/:uuid/terminal/prepare**。通过同源会话、节点授权和已启用的 2FA 后，在服务端登记短时、一次性、绑定用户会话与节点的准备记录。浏览器只持有不具独立授权能力的关联 ID。升级时原子消费并复核授权、Agent 能力和连接状态。保留原操作票据及重连归属检查。迁移完成后拒绝终端 URL 里的 OTP，普通写操作走 `X-2FA-Code`。不把可独立认证的凭据放入 URL。

### A2 · 公开状态页与私有监控的数据边界

- [public.go](../hub/web/rpc/jsonrpc/public.go) 的节点列表会隐藏部分节点并清空地址等字段，但 `publicGetPublicPingTasks` 直接返回任务的 `Clients`，`publicGetPingRecords` 的指定任务汇总分支也有相同赋值。任务关联隐藏节点时，公开响应可能包含其标识。任务名称也不能默认视作已批准的公开别名。
- [public.metric.go](../hub/web/rpc/jsonrpc/public.metric.go) 的 `publicMetricEntityIDs` 对显式请求还允许未列为隐藏的未知 ID。需用删除后保留历史、未知 ID 的夹具验证实际返回范围。不能仅据条件表达式断言已读到历史数据。
- 先统一公开节点、任务、指标和 [WS 上报](../hub/web/api/ws.go) 的可见集合。交叉检查 REST 和直连 RPC。匿名输出限定公开别名与批准指标，排除内部目标、未获准节点及其关联关系。对同时登录的 owner 提供与访客一致的公开预览，避免复用管理员缓存。私有历史按节点动作授权独立查询，不能靠登录状态推断授权。
- [DashboardSummary](../hub/web/platform/dashboard.go) 对非 owner 按**任意节点授权**取节点并带回资源概览。需明确仅持文件等专项权限的账户应看到哪些字段。建议将模块选择器所需最小节点信息与 `node.read` 监控详情分开，先写角色测试，再决定是否调整旧响应。

### A3 · 工作台入口与授权粒度

[管理路由](../hub/web/router/router.go) 先检查角色，再通过 [RequirePlatformAccess](../hub/web/api/access.go) 精确匹配方法与路径。未列出的管理路由需要 `hub.manage`。RPC 另有 [RPCScope](../hub/internal/access/rpc.go)。因此：

- 有 Fabric 单节点读取权限可查询获准节点状态，不能由此打开全网计划、巡检、快照或告警。能打开页面也不代表可以调用其全部接口。
- [动作表](../hub/internal/access/access.go) 有 `network.interface.write`、`network.peer.write`、`network.acl.write`、`network.key.rotate`，原型的“网络写入”只能作为分组。文件读写、终端、命令、Docker 同样独立。
- [自助 2FA](../hub/web/api/admin/2fa.go) 的 status、generate、cancel、enable 已列入例外，disable 和管理会话列表仍受 owner 门槛约束。不要沿用旧报告中“operator 无法自助启用”的判断。
- 首版组合 `GET /api/me`、`GET /api/admin/access/self`、`GET /api/admin/dashboard/summary`。区分用户授权、Agent 上报能力、在线及密钥匹配、功能是否启用。缺少统一的可用性说明，建议见第 3 节。所有写入口继续在服务端重新验证。

### A4 · 原型组合方式与现有构建不兼容

Clarity 的 console、workspace 使用 iframe 演示。现有 [Ops](../hub/web/platform/ops.go)、[Docker](../hub/web/platform/docker.go) 等页面声明 `frame-ancestors 'none'`。正式工作台应加载独立组件，不降低 CSP。共享上下文只传节点、主题与选择版本号，分屏不共享授权、凭据或写操作确认。切换节点要取消旧读取、丢弃迟到结果，活动终端保持原节点标识或明确关闭，禁止自动改绑。

[构建脚本](../scripts/build-frontend.sh) 当前仍打包上游主题，另有 Go 内嵌管理页。[获取脚本](../scripts/fetch-frontend.sh) 会复用本地已有源码。重写时需要独立、可复现的前端构建入口，明确公开页、私有工作台、安装和故障恢复页的路由所有权，保留旧入口回退和[上游来源记录](UPSTREAM.md)。不把设计目录或未核实来源的本地 dist 直接塞进镜像。

## 2. 逐页接口表

下表中 `A` 表示 `/api/admin`，`C` 表示 `/api/admin/client/:uuid`，`F` 表示 `/api/admin/fabric/networks/:id`。RPC 方法通过 `/api/rpc2` 调用。所有页面均以 [Clarity 审阅目录](https://github.com/realLeoKnox/pierops/blob/94136b372a0aa651555ca97e5c6b51cf01ef6a95/docs/design/clarity/review.html) 为设计输入。

### 入口、工作台和管理

| 原型 | 现有接口与证据 | 首版处理及缺口 |
|---|---|---|
| index.html 公开状态 | GET `/api/public`、`/api/nodes`、`/api/recent/:uuid`、`/api/records/load`，WS `/api/clients`，RPC `public:queryMetrics` | 卡片、表格、搜索和曲线可接。先完成 A2，公开展示仅取批准字段。不能将私有总览裁剪后当公开数据。 |
| index.html 私有总览 | GET `A/dashboard/summary`、`A/client/list`、`C`。摘要有 `generated_at` 和各节点可选 `updated_at`、资源、密钥匹配与能力 | 当前值可接。无上报时不能把数值默认零画为真实采样。需补按节点授权的历史数据路径，尤其是允许查看但未公开的节点。 |
| login.html | POST `/api/login`、`/api/logout`，GET `/api/me`。OAuth 依赖 [pierops_oauth](../hub/web/router/routes_oauth_enabled.go) 构建选项 | 按 A1 兼容单次提交。429 按 Retry-After 等待。密码登录关闭、未登录和无权限分别提示。不可将 Basic 认证重新引入。 |
| console.html | `/api/me` 返回原始登录信息，`A/access/self` 返回用户策略，其他响应可能有 status/data 包装 | 导航和主题在前端。菜单要按 A3 区分不可见、无授权、未配置、离线和未知。无需新增全局万能管理接口。 |
| workspace.html | 复用终端、文件、Docker 和告警模块各自接口 | 分屏、拖动及全屏由前端完成。按 A4 处理切换。首版不跨模块同步工作目录，也不借终端执行文件或 Docker 操作。 |
| access.html | GET/POST `A/access/users`、GET/PUT `A/access/users/:uuid`、POST `A/access/audit`。[策略存储](../hub/internal/access/policy.go)按角色与整组 grants 替换 | owner 管理 operator、viewer、disabled。界面可计算差异，但当前 PUT 无预期版本，两个编辑者可能互相覆盖。建议先加版本条件再开放并发编辑，不把前端预览称为审批。 |
| settings.html | GET/POST `A/settings/`、`A/theme/*`、`A/session/*`、`A/2fa/*`、GET `/api/version`。[设置读取](../hub/web/rpc/jsonrpc/admin.misc.go)走全量配置 | 将实例管理与个人账户分开。主题、密度、时区可先本地保存。缺公开字段选择和个人偏好同步。不要将全量配置用于普通账户初始化。 |
| states.html | HTTP 状态、RPC 错误、WS 关闭、节点最后上报时间及业务原因 | 建立共用状态组件。401 登录失效与敏感操作需验证码按请求上下文区分。403 拒绝、409 版本冲突或节点未就绪、429 限流、503 不可用分别处理。写请求不能自动重发。 |
| review.html | 设计索引 | 不发布，无业务 API。 |

### 受控运维和观测

| 原型 | 现有接口与证据 | 首版处理及缺口 |
|---|---|---|
| terminal.html | WS `C/terminal`，`request_id` 用于重连。另有 POST `A/task/exec` 与 GET `A/task/:task_id/result/:uuid` | 终端和命令是两项授权。连接前完成 A1。预设诊断若承诺“只读”，须有服务端固定动作与参数约束，不能用任意命令输入模拟。无权限申请工单流程。 |
| files.html | [文件 RPC](../hub/web/rpc/jsonrpc/admin.file.go) 的 `admin:fileListRoots`、`fileList`、`fileStat`、`fileSearch`、`fileMkdir`、`fileMove`、`fileCopy`、`fileDelete` 等均带 admin 前缀。POST `C/file/upload`、GET/HEAD `C/file/download`、GET `C/file/preview-token` | 目录、受控读写和重命名可接。[Agent](../agent/server/files.go) 对本地策略再检查。预览限制大小和类型，不渲染不可信 HTML，不外送预览凭据。默认只展示获准根。原型确认框不产生审批记录。 |
| docker.html | GET `C/docker/info`、`C/docker/containers`、`…/containers/:id`、其 logs、stats。POST start、stop、restart 需 `confirm` 匹配容器 ID，按账户验证 2FA。[Hub](../hub/web/docker/client.go) 与 [Agent](../agent/internal/docker/adapter.go) | 先接容器列表、详情、日志、即时统计及三种受控操作。镜像数量、挂载和网络摘要不等于独立资源表。缺镜像/网络/卷清单、容器历史时序、创建与删除。首版隐藏，后续优先只读，不代理任意 Docker API。 |
| probes.html | `A/ping/` 与 add、edit、delete、order 管任务。[任务模型](../hub/database/models/pingTask.go)含来源列表、类型、目标和间隔。GET `/api/task/ping`、`/api/records/ping`，RPC [public:getPingMetricStats、public:queryMetrics](../hub/web/rpc/jsonrpc/public.metric.go) | 已有多来源批量统计，按 `entity_ids`、`task_ids` 和时间窗查询，保留 `loss_approximate`。区分无样本、全失败、真实零延迟。缺专项授权私有查询、任务变化后的历史归属保证和受控临时测通。首版只展示定时任务。 |
| fabric.html | `A/fabric/overview`、`A/fabric/networks`、`F/allocations`、`F/allocate`、`F/members/:uuid`、`F/acls`、GET `F/plan`、POST `F/apply`、GET `F/runs`、`A/fabric/runs/:plan_id` | 可实现单核心 IPv4 星型。画布坐标先本地保存。配置成员与分配地址已经写入期望状态，不能在拖拽时调用。现有 [plan/apply](../hub/web/fabric/orchestrator.go) 绑定已存版本和摘要，缺整张未保存草稿的无副作用预演及原子提交。首版分步保存后再预览和应用。 |
| fabric-health.html | GET `A/fabric/nodes/:uuid/status`，POST `F/members/:uuid/inspection`，GET/POST `F/snapshots`，GET `F/snapshots/:snapshot`、`F/patrol`。[观测模型](../hub/internal/fabric/inspection.go) | 期望、Peer 实测差异、在线和拨测分栏。采样引用绑定网络、操作者与版本。缺拨测任务到 Fabric 成员及路径的可靠关联，未绑定时显示未知。普通目标 RTT 不证明经过指定隧道。隐藏页面不主动触发巡检。 |
| alerts.html | GET `F/alerts`、POST `F/alerts/:alert/ack` 携带 `last_snapshot`，另有 `F/notices`、`A/notification/offline` 与渠道配置。见 [Fabric 告警](../hub/internal/fabric/alerts.go)、[通知设置](../hub/web/rpc/jsonrpc/admin.notification.go) | 先仅展示 Fabric 事件，沿用原确认和关闭逻辑。离线通知配置不是事件列表。缺跨来源事件 ID、去重、统一筛选分页、限时静音和规则生命周期。确认不等于恢复，未接入来源不能显示零告警。 |
| identity.html | GET `A/identity/nodes`、`A/identity/nodes/:uuid/audits`，POST `…/manage`。[投影](../hub/internal/machine/admin.go)有序列、完整指纹、签发 CA 标识、剩余时间、续期、撤销与完整性字段 | 可接证书和单节点历史，冻结、恢复、撤销等按原动作确认。分别显示 Fence、撤销水位和在线状态。缺完整信任域/签发槽位的管理视图。离线 Root 和密钥操作继续留在 CLI。 |
| audit.html | GET `A/audit/events`、`…/export`、`A/audit/recordings`、`…/:id`。[事件查询](../hub/web/platform/audit.go)支持 actor、client_uuid、action、outcome、q、from/to、limit/offset | 可接查询、导出和回放。身份、授权、Fabric 运行记录各有来源。缺稳定的跨域请求关联与统一证据时间线。首版按来源跳转，不按时间接近推定因果，也不把允许等同执行成功。 |
| executor.html | 通用命令任务和配置发布都不提供 Executor 的租约、attempt、产物冻结和独立审批 | 规划冻结。无生产入口，不映射到 task/exec。另见 [Hub 只读 MCP 讨论](https://github.com/realLeoKnox/pierops/blob/94136b372a0aa651555ca97e5c6b51cf01ef6a95/docs/design/HUB-ADVISORY-MCP-DISCUSSION.md)，本轮不实施两者。 |

### workflows.html 的四个流程

| 流程 | 可复用的实现 | 首版范围 |
|---|---|---|
| 首次安装 | [安装控制器](../hub/web/install/install.go)激活时提供 GET `/api/install/status`、POST `/api/install/complete` 和分块上传。处理初始账户、站点、指标库配置等 | 保留原安装模式和停用后拒绝。缺完整环境检查、离线信任初始化编排与跨组件计划预演。只给操作清单，不让 Web 托管根私钥。 |
| 节点注册 | [管理端](../hub/web/enrollment/handler.go) GET/POST `A/enrollment/grants`、POST `…/:id/revoke`、GET identities、audits。Agent 走 `/api/enrollment/v1` 的 bootstrap、redeem、recover/challenge 和 recover/complete | [Grant](../hub/internal/enrollment/enrollment.go)默认 15 分钟，范围 1 分钟至 24 小时，未选能力默认为 monitoring。原型的 10/30/60 分钟可用。凭证限首次展示，不进入浏览器持久存储。区分已签发、已连接和可运维。 |
| 配置审批 | `A/config/nodes/:uuid` 下 GET context、current、receipt、active，POST [preview、review-publish](../hub/web/provisioning/review.go)。预览提交 confirm_uuid 与 proposal，发布绑定 confirm_uuid 与 review_id | 未配置时 [handler](../hub/web/provisioning/handler.go) 可返回 503。仅接[签名提案](../hub/protocol/v2/provisioning.go)允许的监控参数和能力请求。当前是同一 owner 检查后发布，不能称为双人审批。409 后重新预览。区分发布、签收和实际生效。 |
| 备份恢复 | GET [A/download/backup](../hub/web/api/admin/download.go) 生成并落盘归档，`A/upload/*` 支持上传。[数据库恢复](../hub/web/recovery/recovery.go)在专用模式处理连接配置 | 不能把 ZIP 或 DSN 修复标为完整恢复。缺统一恢复点、分域清单、预检与隔离演练结果。首版保留[操作指南](OPERATIONS.md)和人工核对，禁止页面预加载触发备份，不开放一键覆盖。 |

## 3. 建议新增或调整的接口

下表都是**提案**，尚未注册。路径以第 2 节缩写表示。优先复用已有处理逻辑，避免出现两套授权规则。

| 顺序 | 变更建议 | 数据与失败行为 |
|---|---|---|
| 1 | 收紧现有 login、公开任务、记录、指标与 WS 返回值 | 采用 A1、A2 规则。无公开授权时不返回关联 ID，过滤后重新计算统计与总数。保留非敏感响应兼容性，记录客户端迁移清单。 |
| 2 | POST `C/terminal/prepare`，配套升级现有 WS | 准备结果仅含关联 ID 和过期时间。过期、复用、换会话、换节点、期间撤权均拒绝，失败不建立 Agent 终端。重连继续校验原会话归属。 |
| 3 | GET `A/access/capabilities`，仅在现有三项读取不能解释状态时增加 | 返回当前主体可见模块、可选功能是否配置、当前选择节点的可用动作与原因枚举、观测时间。不可见节点不返回详情。不签票、不主动探测、不暴露密钥。响应只能辅助解释，不能代替操作鉴权。 |
| 4 | POST `A/monitoring/query`，只读、按节点授权的私有查询 | 复用现有指标存储和统计，输入节点、指标或任务、时间窗、点数上限。逐节点校验 `node.read`，混合无权请求整批拒绝。结果含来源、任务、协议、采样时间、样本数、近似标记与空值原因。限制来源数、查询跨度与返回大小。若已能用现有方法安全覆盖则不增加路由。 |
| 5 | GET/PUT `A/access/users/:uuid` 增加策略版本 | 读取返回版本，写入带期望版本。事务比较后再替换，陈旧版本 409 且无部分写入。先处理旧 UI 及 RPC 写入兼容性，避免仅 REST 有版本检查。 |

新增受限账户 REST 路由时同步检查平台白名单、handler 的主体/节点验证和[浏览器写操作防护](../hub/web/security/mutation.go)。只有确需直连 RPC 时才增加相应 RPC 授权，不用放宽 `hub.manage` 解决页面 403。以上方案都不需要开放新的通用 Agent 执行能力。

## 4. 下一步开发计划

按顺序独立提交，先覆盖能够暴露差异的回归，再修改实现。下列为未来开发完成条件，本次没有执行。

| 轮次 | 交付物 | 完成条件 |
|---|---|---|
| 1 · 会话和公开边界 | 分两次提交处理 A1 的登录响应与 A2 的公开可见性。盘点仍读取正文令牌的现有客户端。 | 错密、缺码、错码同类拒绝，成功仅通过安全 Cookie 建立会话，退出失效。公开/隐藏/已删除节点混合夹具在 REST、RPC、WS 和聚合结果一致。owner 的公开预览不多出节点。 |
| 2 · 终端与工作台权限 | 落实 prepare 与握手流程，补角色 × 节点 × 动作表，明确专用权限能读到的摘要。根据实际差异决定是否加 capabilities。 | 覆盖准备记录过期、并发消费、撤权、重连错绑、OTP 不入 URL。viewer、operator、owner 和 disabled 正反例覆盖，终端、文件、Docker 与网络权限不互相授予。 |
| 3 · 监控与权限编辑 | 按需补私有监控查询和策略并发控制。给前端提供脱敏响应样例、错误表与缓存规则。 | 两来源同目标、多协议、无样本、全失败、近似丢包、无权节点均有明确结果。并发修改仅一份生效，过期草案不能覆盖新授权。 |
| 4 · 首版接入说明与候选冻结准备 | 形成单一前端指南，列出正式页面、路由归属、请求示例、模块生命周期、构建与回退方案，逐项标注可用、只读、暂不展示。 | 原型 19 页均有归属。前端可用夹具开发，无需管理员密钥、真实节点或生产数据。记录新候选 SHA 和待验证差异，另行安排实机复验。 |

**后续迭代单列。** 首版稳定后再按需求选择 Docker 独立资源只读清单、跨来源事件与静音、Fabric 整图预演、路径绑定拨测、审计关联、完整备份恢复编排。每项先明确数据所有者、权限和失败恢复方式。Executor、分析 MCP、多核心网络、通用执行与生产部署均不在本计划内。

**本轮结论。** 可开始后端兼容修复和前端接口准备。完整 UI 重写、RC1.1 实机签收与生产试运行仍是分别决策的事项。旧候选的[复验任务书](acceptance/RC1.1-MUSE.md)保留原版本，不将本次静态审查计入通过项。
