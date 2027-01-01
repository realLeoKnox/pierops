# PierOps Clarity 前端开发交接指南

2027-01-01 · 第四轮 · 供接手正式前端的 Agent 使用

> **2027-01-01 前端首批实现**　运行时代码已在交接基线之后变化。第 2 节仍是目标范围，已落地页面、构建与回退见第 8 节。第 9 节保留交接时的历史基线，不能作为新包签收依据。

**从这里开始。** 先在独立工作目录用离线夹具实现公开页、登录、工作台和节点详情。让同一个模块能独立打开，也能由工作台挂载。通过权限与切换回归后再接受控操作。没有后端支持的按钮不要发布。本文只固定接口与交接基线，未批准实机操作、合并或发布。

## 1. 取对代码和设计

| 对象 | 不可变依据 | 用途 |
|---|---|---|
| Hub / Agent 运行时候选 | [0964f775f3ae2cb94d478f995e82b47c78106abe](https://github.com/realLeoKnox/pierops/commit/0964f775f3ae2cb94d478f995e82b47c78106abe) | 来自 feature/fabric-batch-inspection。用本次交接提交读取本文、夹具和校验脚本。运行时 SHA 不含这三个文件 |
| 视觉参考 | [94136b372a0aa651555ca97e5c6b51cf01ef6a95 / docs/design/clarity](https://github.com/realLeoKnox/pierops/tree/94136b372a0aa651555ca97e5c6b51cf01ef6a95/docs/design/clarity) | main 上 19 个 HTML、shell-bridge.js、fabric-source。只读提取，勿切换当前工作树或将设计分支当运行时 |
| 上游基准 | [komari-web 0321789](https://github.com/komari-monitor/komari-web/tree/0321789bc1989e53df729dfc98bed2a2800c39c6) | 兼容性对照和回退，保留[来源及许可记录](UPSTREAM.md)。本地 frontend/ 可能是已修改、未跟踪的副本 |

在含交接提交的仓库根目录执行。缺少指定 Git 对象时先通过已有授权获取相应分支，再核对完整 SHA。无需启动 Hub、获取账号或联系任何节点。

```sh
git status -sb
git rev-parse HEAD
design=94136b372a0aa651555ca97e5c6b51cf01ef6a95
refdir=$(mktemp -d)
git archive "$design" docs/design/clarity | tar -x -C "$refdir"
printf '%s\n' "$refdir/docs/design/clarity/review.html"
node scripts/check-clarity-handoff.mjs
```

**视觉约束。** 默认 Clarity 浅色，背景 #f5f6f8、白面板、正文 #20252d、强调 #2557ea，细边框与 7px 圆角。深色保留 Control，Atlas 只作对照。登录沿用定稿双栏和窄屏堆叠。桌面紧凑表格保留来源、单位、时间，窄屏折叠次要列并保留风险确认。键盘可切换及退出分屏、焦点回到触发按钮。风险和未知必须带文本。图标、字体、构建依赖核对许可并随包提供，不加载远端脚本。

若仅收到本文件，先从开发分支取回同一交接提交的 [夹具](fixtures/clarity.mjs) 和 [检查脚本](../scripts/check-clarity-handoff.mjs)。校验脚本需要本地具备两个固定 Git 对象，直接导入夹具只需支持 structuredClone 的 JS 环境。

## 2. 19 页接入表

下表的 **目标位置是前端建议**。只保留现有服务端路由。工作台以 `/admin/dashboard?view=<模块>&node=<UUID>` 表达可恢复的选择，view 和 node 均需白名单校验。公开站点、现有终端及安装恢复保留独立入口。表内“可接”表示存在接口，仍受当次授权与部署条件约束。“只读”是首版产品范围，“保留原页”表示需要操作时跳转已有内嵌页，“隐藏”不注册生产入口。不凭原型名称发明 API。

| 设计页 | 目标位置与首版范围 | 调用与最低权限 | 界面行为和缺口 |
|---|---|---|---|
| `index.html` | 公开 / 只读，私有 overview 只读 | 公开 `GET /api/public`、`GET /api/nodes`、`GET /api/recent/:uuid`、`GET /api/records/load`、`WS /api/clients`。私有 `GET /api/admin/dashboard/summary`、`POST /api/admin/monitoring/query` | 两套数据源。公开列表仅用批准字段，私有曲线要 node.read。无 updated_at 显示暂无采样。不得从私有列表生成公开预览 |
| `login.html` | /admin/login、首页及受限弹窗，可接 | `POST /api/login`、`GET /api/me`、`POST /api/logout` | 单次提交密码与可选验证码。保留登录禁用状态。OAuth 仅按实际构建与配置显示。信任架构图为说明 |
| `console.html` | /admin/dashboard，工作台外壳，可接 | `GET /api/me`、`GET /api/admin/access/self`、`GET /api/admin/access/capabilities` | 按角色和 modules 建菜单。选定节点后按 actions 和 readiness 解释当前可用性。禁止通过探测管理接口推断角色 |
| `workspace.html` | workspace，组合容器，可接 | 复用 console 的可见节点及各子模块接口，独立授权 | 上下或左右分屏，支持全屏和独立打开。共享主题和节点选择，不同步路径、凭据或写入确认。告警仅 owner |
| `terminal.html` | /terminal?uuid=…，可接 | terminal.open，`POST /api/admin/client/:uuid/terminal/prepare`、`WS /api/admin/client/:uuid/terminal`。独立命令见第 5 节 | 独立会话和录制。禁止自动执行诊断、伪装只读命令、复用其他面板的通道 |
| `files.html` | files，可接 | file.read / file.write，`POST /api/rpc2` 的 admin:file 系列，`GET /api/admin/client/:uuid/file/download`、`POST /api/admin/client/:uuid/file/upload` | 授权目录树、受限预览与确认后写入。不渲染不可信 HTML，不把文件交给第三方预览 |
| `docker.html` | docker，容器可接 | docker.read，`GET /api/admin/client/:uuid/docker/info`、`GET /api/admin/client/:uuid/docker/containers`。生命周期操作另需 docker.write | 容器详情、即时统计、日志和启停。隐藏独立镜像、卷、网络清单、历史曲线、创建及删除 |
| `probes.html` | probes，只读 | node.read，`GET /api/admin/monitoring/probes/:uuid`、`POST /api/admin/monitoring/query`。公开另用 `GET /api/task/ping`、`GET /api/records/ping` | 每来源、任务、协议独立曲线。受限用户只展示任务 ID 与当前协议。管理任务清单 `GET /api/admin/ping/` 仅 owner。隐藏临时测通 |
| `fabric.html` | fabric，先只读，写入保留原页 | network.read 可 `GET /api/admin/fabric/nodes/:uuid/status`。owner 可 `GET /api/admin/fabric/networks` 和计划相关接口 | 单核心 IPv4 星型。React Flow 优先，X6 仅对照。拖线只改内存草案，无整图事务或多核心。布局变化不能发请求改拓扑 |
| `fabric-health.html` | fabric-health，只读历史，主动巡检保留原页 | owner，`GET /api/admin/fabric/overview`、`GET /api/admin/fabric/networks/:id/snapshots`、`GET /api/admin/fabric/networks/:id/snapshots/:snapshot` | 快照按网络、成员和 revision 校验。在线、配置、观测、可达性各自呈现。无隧道路径绑定时矩阵显示未知 |
| `alerts.html` | alerts，Fabric 只读及确认可接 | owner，`GET /api/admin/fabric/networks/:id/alerts`、`POST /api/admin/fabric/networks/:id/alerts/:alert/ack` | 确认与关闭分别读取 acknowledged_at、closed_at。隐藏跨来源事件、统一静音和规则路由，未接入来源不显示零 |
| `identity.html` | identity，只读，写入保留原页 | owner，`GET /api/admin/identity/nodes`、`GET /api/admin/identity/nodes/:uuid/audits` | 按 node_uuid 绑定，page 从 0 开始。证书、身份状态、冻结与撤销水位独立展示。禁止 Web 托管离线根私钥 |
| `access.html` | access，可接 | owner，`GET /api/admin/access/users`、`POST /api/admin/access/users`、`GET /api/admin/access/users/:uuid`、`PUT /api/admin/access/users/:uuid`、`POST /api/admin/access/audit` | 角色 × 节点 × 动作。完整替换前展示差异，版本冲突需重读。owner 不可编辑。草案预览无审批效力 |
| `audit.html` | audit，只读 | owner，`GET /api/admin/audit/events`、`GET /api/admin/audit/events/export`、`GET /api/admin/audit/recordings`、`GET /api/admin/audit/recordings/:id` | 查询、显式导出、回放。禁用重放执行和批量清理。按证据来源跳转，时间相近不足以关联请求 |
| `settings.html` | settings，个人安全可接，实例管理保留原页 | 个人 `GET /api/admin/2fa/status`，版本 `GET /api/version`。owner 专用 `GET /api/admin/settings/`、`GET /api/admin/session/get` | 主题、密度只保留非敏感本地偏好。禁止把全量设置作为公共初始化数据。隐藏偏好云同步、任意公开字段编辑 |
| `workflows.html` | workflows，分四个流程保留原入口 | 安装与恢复由独立模式接管。owner 注册 `GET /api/admin/enrollment/grants`，配置 `GET /api/admin/config/nodes/:uuid/context` | 见第 6 节。隐藏根证书托管、双人审批、一键完整恢复 |
| `states.html` | 组件库，只在开发环境 | 无专属接口，复用第 3 节的传输状态 | 覆盖加载、空、拒绝、过期、部分成功、未知与确认。禁止将错误展示为成功空表 |
| `review.html` | 设计索引，隐藏 | 无接口 | 仅本地审阅，不打包静态演示或模拟数据 |
| `executor.html` | EX0–EX6 冻结，隐藏 | 无获准接口 | 不建路由、权限、任务或部署按钮，严禁借用命令接口模拟 Executor |

现有落点由 [Hub 路由](../hub/web/router/router.go)、[主题分发](../hub/web/public/public.go)与[平台白名单](../hub/web/api/access.go)决定。`/admin` 跳转到 `/admin/dashboard`。现有 `/api/admin/{dashboard,ops,docker,fabric,identity,enrollment,access,audit}/ui` 是独立 HTML，按实际模块与角色提供同源整页链接。不得用 iframe 绕过 frame-ancestors，不降低 CSP。原型 shell-bridge.js 的消息不能赋权。

## 3. 网络层与界面状态

先实现三个窄适配器。浏览器同源、HTTPS、credentials 设为 same-origin，私有请求用 no-store，除退出流程外拒绝重定向，不存管理员 API Key。所有动态路径段分别 encodeURIComponent，查询参数用 URLSearchParams。错误提示只输出允许展示的短文案。禁止收集请求正文、完整 URL、文件内容、二维码、命令、终端帧和敏感头。

| 适配器 | 解码和示例 |
|---|---|
| REST | 常规成功读取 `{status:"success",data:…}`，空操作允许缺 data。先检查 HTTP 和业务状态，失败保留状态码、受控的错误类型和允许展示的部分结果。特例见下文。请求头 Content-Type 按实际负载，JSON 使用 application/json |
| JSON-RPC | 同源 POST /api/rpc2。例 `{"jsonrpc":"2.0","id":1,"method":"admin:fileList","params":{"uuid":"demo-b","path":"/demo"}}`。必须核对 id，HTTP 200 仍需识别 error。只按方法白名单编码。文件列表 result 可为数组或含 entries 的对象 |
| WS / 二进制 | 仅在需要时创建连接。公开 WS 发送文本 get 或 get 加空格和公开 UUID。终端另走握手。下载、导出、二维码先检查 HTTP 与 Content-Type，错误 JSON 不能保存为文件。不要对二进制强制 JSON 解码 |

**登录与退出。** POST /api/login 的 JSON 字段为 username、password、2fa_code，验证码使用字符串保留前导零。三处入口共用表单。成功由 Hub 设置 HttpOnly Cookie，正文 data 为空对象。随后 GET /api/me 直接读取裸对象 `{"logged_in":false,"username":"Guest"}` 或 logged_in、uuid、username、access_role、2fa_enabled 等。退出 POST /api/logout 成功为 **302 到 /**，使用同源表单导航或专门的退出适配器。清空私有状态、关闭连接并确认不再登录。失败时提示会话可能仍有效。无 HTTP Basic、无浏览器持久令牌。敏感写入按现有端点用 X-2FA-Code 单次提交，不在 URL 或普通读取中携带。

| 状态 | 处理 |
|---|---|
| 400 / 415 | 展示参数或编码错误，保留非敏感输入。版本缺失须先读取详情 |
| 401 | 登录统一提示凭据无效。私有调用先查 me，区分会话失效和需重新输入敏感验证码。清空验证码，不自动重放 |
| 403 / 404 | 登录 403 可为密码登录已禁用。业务拒绝或资源不可见时移除旧数据并刷新权限，禁止替换成第一个可用节点 |
| 409 | 策略冲突重读，Fabric 废弃旧计划，配置重新预览，终端检查控制条件。按端点处理 |
| 429 / 503 | 读取按 Retry-After 或有上限退避。503 展示不可用或未配置，不填零、不降级走公开数据 |
| 网络中断、WS 关闭或写入超时 | 写入结果未知，先查任务、审计或运行状态，不自动重发。批量结果逐节点显示。禁止把收到 task_id、已授权或已签票直接显示为成功 |

## 4. 组件契约与监控

建议为每个独立模块提供 mount(container, context)、update(context)、dispose()。context 仅含当前账户的内存作用域标识、节点 UUID、主题及递增的 selectionVersion。工作台只管理布局和选择。模块自行获取权限数据，授权和写入确认都不从父组件继承。

1. **进入**。先读 me，再读 capabilities。选择节点后请求 `GET /api/admin/access/capabilities?node=demo-a`。根 modules 生成导航，节点 modules 生成入口，actions 表示用户获准动作，capabilities 是 Agent 声明与授权的交集，readiness 仅按节点查询。ready 不代表执行完成。不能把命令、文件写或 Docker 写隐含为读取。
2. **切换**。先递增版本、取消旧请求、清除旧列表和草案。响应必须同时匹配账号、节点、版本，Fabric 还要匹配网络与 revision。A→B→A 也要拒绝第一份 A 响应。已有终端保留清晰的原节点标签或用户确认关闭，永不自动改绑。
3. **隐藏或卸载**。隐藏时停前台轮询、预览和巡检触发，取消在途读取并丢弃迟到结果。恢复时先复核权限，避免补发积压轮次。卸载时释放定时器、事件、WS、Blob URL、终端、画布和验证码。登出时全局清理。Service Worker 不缓存 /api、私有文档或敏感导出。
4. **当前值**。只在具备 node.read 且 updated_at 存在时展示 cpu_usage、mem_used、disk_used、net_up、net_down 等。generated_at 是查询时间。0 是有效值，缺字段、离线、未采样及权限不足分别显示。签名信息缺失不能推断密钥不匹配。
5. **公开历史**。GET /api/records/load 使用 uuid、load_type、hours，GET /api/records/ping 使用 uuid、task_id、hours。可选 RPC public:queryMetrics 和 public:getPingMetricStats 仅在公开数据源使用。公开预览始终使用公开接口，遵守站点可见性，不携带管理范围缓存。
6. **私有历史**。任务发现用 next_after 翻页，值为 0 结束。示例请求如下。不要按目标名称合并来源。任务与目标历史有归属限制，详见 [ACCESS](ACCESS.md)。

```json
{"entity_ids":["demo-a"],"metric_keys":["cpu.usage"],"task_ids":[7,8],"start":"2026-12-01T00:00:00Z","end":"2026-12-01T00:10:00Z","max_points":20}
```

按 entity_id、metric_key、task_id 分组，展示 current_protocol。bucket 是 UTC 桶起点，可能早于请求起点。value 可为 null，loss 为百分比，loss_approximate 需显示近似标志。no_samples、all_failed、mixed_unknown_loss、mixed_failures、history_boundary 单独解释。不得跨 history_after 连线。每批最多 16 来源、8 任务、31 天，max_points 2–1000，来源 ×（指标 + 任务）× 点数 ≤ 10000，正文 ≤ 16 KiB。任一节点越权整批拒绝。

## 5. 运维模块的边界

**终端。** 参照 [握手实现](../hub/web/api/terminal/prepare.go)、[转发](../hub/web/api/terminal/forward.go)及[主题适配器](../scripts/frontend-terminal.mjs)。先 POST prepare，空正文、无查询参数，按需带 X-2FA-Code。读取 data.prepare_id 与 expires_at，30 秒内同源升级到 `/api/admin/client/<uuid>/terminal?prepare_id=<一次性引用>`。准备与升级需同一 Hub 实例。服务端文本控制消息返回 request_id，区分等待提示与二进制终端输出。按键通过二进制帧发送，窗口变化发文本控制帧 `{"type":"resize","cols":100,"rows":32}`，用户明确结束会话发 `{"type":"close"}`。掉线后只允许同一会话使用单独的 request_id 查询参数重连。禁止混用两种引用、重复消费、在 URL 写 OTP 或把引用持久化。升级失败后重新准备。WS 失败不能依赖浏览器暴露 HTTP 细节。

**独立命令。** command.exec 才可 `POST /api/admin/task/exec`，正文 command、clients 数组。仅 command.read 可 `GET /api/admin/task/:task_id/result/:uuid`。无读取权限时只显示已提交。按 [ops.js](../hub/web/platform/ops.js) 区分目标、退出状态与输出。首版没有通用“安全诊断”自动执行器。

**文件。** 先 admin:fileListRoots，再以 uuid、path 调 admin:fileList、admin:fileStat、admin:fileSearch。写入用 admin:fileMkdir、admin:fileMove、admin:fileCopy、admin:fileDelete，移动与复制使用 source、destination。只在可见根内操作，服务端及 Agent 再校验。预览优先限长纯文本，下载用 path 查询参数，支持 `HEAD /api/admin/client/:uuid/file/download`。分块上传同一路径切换 operation，init 提交 path、size、chunk_size，chunk 携 upload_id、chunk_index 与二进制，merge 或 cancel 携 upload_id。逐请求遵守敏感操作校验，未实现完整取消和错误处理前保留原流程。见[传输实现](../hub/web/filemanager/transfer.go)。

**Docker。** containers 可带 all=true。详情、日志和实时统计分别用 `GET /api/admin/client/:uuid/docker/containers/:id`、`GET /api/admin/client/:uuid/docker/containers/:id/logs`、`GET /api/admin/client/:uuid/docker/containers/:id/stats`。仅允许 `POST /api/admin/client/:uuid/docker/containers/:id/start`、`POST /api/admin/client/:uuid/docker/containers/:id/stop`、`POST /api/admin/client/:uuid/docker/containers/:id/restart`。正文 confirm 必须与选中 ID 完全一致，另有 timeout、reason。清除验证码并核对结果 id、action、status。不要暴露 Docker socket、原始环境变量或伪造时序曲线。见 [docker.js](../hub/web/platform/docker.js)。

**Fabric。** 复用 [fabric.js](../hub/web/platform/fabric.js) 现有动作条件。单节点状态的 planned_state 与 observed 分列。permission_denied 表示观测受限。仅 owner 展开网络级数据。

| 操作 | 路由与状态约束 |
|---|---|
| 拓扑读取 | `GET /api/admin/fabric/networks/:id/allocations`、`GET /api/admin/fabric/networks/:id/acls`、`GET /api/admin/fabric/networks/:id/plan`。展示 warnings、ready、base_revision、target_revision、plan_digest |
| 计划与运行 | 原页 `POST /api/admin/fabric/networks/:id/apply` 绑定 base_revision、confirm_digest。结果由 `GET /api/admin/fabric/networks/:id/runs`、`GET /api/admin/fabric/runs/:plan_id` 核对。节点变更后重新预览。单个 API 成功不证明全网收敛 |
| 成员与密钥 | 原页 `DELETE /api/admin/fabric/networks/:id/members/:uuid` 绑定 confirm_uuid、base_revision。换钥 `POST /api/admin/fabric/nodes/:uuid/rotate-key` 绑定 interface、network_id、confirm=ROTATE。独立校验 network.key.rotate。保留地址隔离和需要再次应用的提示 |
| 巡检 | 原页 `POST /api/admin/fabric/networks/:id/members/:uuid/inspection` 绑定 base_revision。`POST /api/admin/fabric/networks/:id/snapshots` 绑定 base_revision 与 sample_refs。主动巡检会访问节点，不能以页面预取触发。后台策略读取 `GET /api/admin/fabric/networks/:id/patrol`，与前台可见性分开 |
| 告警 | ack 提交当前 last_snapshot，刷新原网络列表。通知策略 `GET /api/admin/fabric/networks/:id/notices` 仅展示，禁止试发。快照或告警已变更时先重读，确认不会关闭故障 |

## 6. 管理与专用流程

- **授权**。以 GET 详情的 user.access_role、grants、version 初始化。PUT 示例 `{"role":"viewer","grants":[{"client_uuid":"demo-a","action":"node.read"}],"expected_version":3}`。成功取 data.version。直连 admin:accessSetPolicy 另带 uuid，冲突 -32045。不得将最新版本直接套到旧草案。保留[管理页的切换与冲突处理](../hub/web/platform/access.js)。
- **账户安全**。个人 `POST /api/admin/2fa/generate` 携 password，返回 PNG 和 X-Binding-ID。用该头配合 X-2FA-Code 调 `POST /api/admin/2fa/enable`，取消用 `POST /api/admin/2fa/cancel`。关闭弹窗销毁图像和绑定引用。disable 沿用 owner 门槛。会话列表是扁平 current 和 data，`POST /api/admin/session/remove` 仅提交列表里的 session 管理标识。禁止读取 Cookie 作为参数。
- **审计**。列表按 actor、client_uuid、action、outcome、q、from、to、limit、offset 查询，时间用 RFC3339。读取 data.items 与 total。导出按实际响应格式下载。区分授权决定、执行结果、录制截断与录制失败。禁止串联无共同请求标识的事件。
- **Identity**。原页 `POST /api/admin/identity/nodes/:uuid/manage` 验证 action、confirm_uuid、reason，撤销指定证书另带 serial，撤销迁移 Grant 另带 grant_id。凭据只在专用显示区短暂展示。详情见 [identity.js](../hub/web/platform/identity.js)。

| workflows 的独立入口 | 首版交接 |
|---|---|
| 首次初始化 | 保留 [安装控制器](../hub/web/install/install.go) 的 /install，专用模式 GET /api/install/status、POST /api/install/complete。普通 SPA 不接管路由、不自动提交安装 |
| 注册 | 原页 `POST /api/admin/enrollment/grants` 使用 node_name、enrollment_purpose、allowed_initial_capabilities、ttl_minutes。凭据一次显示，`POST /api/admin/enrollment/grants/:id/revoke` 带 reason。签发、连接、可控制分别判断。浏览器不代替 Agent 注册 |
| 配置发布 | 原页在 /api/admin/config/nodes/:uuid 下 GET context、current、receipt、active。POST preview 携 confirm_uuid、proposal。POST review-publish 携 confirm_uuid、review_id。预览、发布、签收、生效分开显示。单 owner 确认，无双人审批 |
| 备份与恢复 | `GET /api/admin/download/backup` 会实际创建归档，绝不预取。[数据库恢复](../hub/web/recovery/recovery.go) 使用 /database-recovery 专用模式，只做连接修复。完整恢复仍需[操作手册](OPERATIONS.md)和隔离演练，首版不提供一键覆盖 |

## 7. 离线开发与交付顺序

[夹具模块](fixtures/clarity.mjs) 仅供开发和单测。每个场景返回独立副本，含 method、path、可选 request、HTTP status 和 body。只挑选渲染字段，不能用于生成完整 DTO。按场景手动注入测试适配器，未匹配请求直接报错，不允许转发到真实服务器。不要导入生产入口、Service Worker 或 Docker 产物。

```sh
node --input-type=module -e 'import {fixture,scenarios} from "./docs/fixtures/clarity.mjs"; console.log(scenarios, fixture("history").body.data.series)'
```

| 顺序 | 输入场景 | 前端 Agent 需交付的本地测试 |
|---|---|---|
| 1 公开、登录与框架 | guest、publicNodes、me、factor、summary | Guest 无私有请求。切换登录态清空上一个账号。普通账号无法看到实例管理。桌面与窄屏均可操作 |
| 2 节点、历史与状态 | unavailable、probes、history、forbidden、noStore | Archive 只有文件入口。Atlas 有终端授权但示例密钥不匹配。曲线区分零、空、失败、近似、历史截断。403 和 503 不显示旧值 |
| 3 独立模块及组合 | fileList、containers、terminalBlocked，另用桩模拟 WS 控制帧与二进制输出 | 文件列表与容器例子属于不同权限场景。A→B→A、断线、撤权、迟到读取、关闭分屏均清理旧状态。禁止自动执行真实命令、传输或换钥 |
| 4 管理与证据 | ownerPolicy、stalePolicy、grantsDisabled、identities、audit、observedDenied、acknowledged | 过期草案不能重发，确认过的告警仍可未恢复，空身份和空审计无伪造数据。PKI 未配置时禁用签发。Fabric 已配置但无权观测时不能显示健康。保留旧入口与冻结项，未完成页面不进菜单 |

每一项提交模块、模拟回归及 DEVLOG。交付时附带页面映射差异、桌面和窄屏截图、键盘路径、网络请求清单与未接功能。浏览器截图只用虚构数据。真实连通性、真实权限拒绝和部署验收另行安排。

## 8. 构建、切换与回退

### 前四轮集成范围

| 路径 | 已实现 | 仍保留原实现或暂缺 |
|---|---|---|
| / | 默认主题的公开卡片与表格、分组搜索、节点详情、公开记录和按需拨测。公开 WS 请求 get，失败时状态未知 | 自定义首页仍按现有主题选择。Clarity 不插入站点自定义 HTML |
| /admin/login | 同源密码、可选动态验证码、错误及限流、深浅主题与移动布局。私站未登录访问首页时使用同一登录组件 | 启用 OAuth 或关闭密码登录时保留“其他登录方式”。受限启动模式继续用原页 |
| /admin/dashboard | 按权限生成导航、切换表格或卡片、节点可用性、账号退出。可带 node 参数。节点详情读取私有资源历史及按任务的拨测序列 | 命令工作台保留原页。个人安全和组合分屏见第四轮 |
| /admin/dashboard?view=terminal | 按钮发起空 POST 准备，同源 WS 连接，支持键盘、尺寸调整、心跳、手动恢复和结束 | 直达 /terminal 仍用原版。WebSSH 通过 Agent 和 Hub，浏览器不接收 SSH 凭据 |
| /admin/dashboard?view=files | 授权根、上下级目录、本目录过滤、64 KiB 纯文本预览、下载、新建目录、复制、重命名、删除、分块上传 | 同目录操作，不显示符号链接。无跨目录移动、递归搜索、断点续传或在线编辑 |
| /admin/dashboard?view=docker | Engine 摘要、含停止容器的列表、详情、即时统计、最近 100 行日志、启停和重启 | 单次采样，需再次选择容器更新。无创建、删除、镜像管理或流式日志 |
| /admin/dashboard?view=probes | 切换来源节点，按 8 个任务一页对比 1 小时、24 小时或 7 天延迟、丢包及历史边界 | 每个任务最多请求 120 点，列出最近 30 个桶。无主动探测、任务编辑和跨节点合并 |

可见时每 15 秒更新总览及权限，隐藏时取消请求和关闭详情。详情显示打开时的快照，切时间窗重新查询，拨测展开后才读取。登录态与节点信息不写入持久存储，仅主题和列表密度例外。前端不代替后端授权。样式和三份品牌 SVG 基于 94136b3 的 Clarity 设计。独立源码位于 [web/clarity](../web/clarity)，单页内联构建使用脚本摘要 CSP。所有脚本和样式随包交付，无外链字体或演示夹具。

### 工具页操作与限制

- 上表的工具入口可加 `&node=<UUID>`。选择节点时重新导航。省略节点时选用首个有对应读取或终端权限的节点，当前选择失效后不自动改投其他节点。工具栏刷新重新核对权限，目录、容器与曲线有独立刷新按钮。只在动作就绪时提供受控操作。请求清单见第 4、5 节。页面隐藏、退出或撤权时清理工具，前台刷新不会自动发起连接或写入。
- Tab 选择节点及操作按钮，方向键切换列表，Enter 激活按钮。连接后焦点转入终端，Tab 交给远端 shell。用页面的结束按钮退出。隐藏页面会关闭连接并丢弃恢复引用，未确认远端进程停止。不要用隐藏标签维持会话。终端只在显示中的当前页面内允许尝试恢复网络中断的会话。
- 文件写入需确认目标。删除还需输入原名，删除目录包含其子项。上传使用 1 MiB 分块，核对偏移后合并。每次请求沿用该次提交的动态码，慢传输遇验证码过期可失败。分块中可取消，取消回执仅表示 Hub 已处理会话。关闭页面、超时或合并结果未知时需另查远端目标和临时文件，不自动重传。
- 容器操作要求输入所选短 ID。动态码按需填写，提交后清空，仅用请求头传递。回执未匹配时重新读取再决定是否操作。日志和文件内容作为文本显示。真实运维仍需核对代理、会话、审计录制、Agent 文件边界与实际容器状态。

### 第三轮管理页

第 2 节的交接建议对应原始候选。以下是第三轮实际接入范围。均使用 `/admin/dashboard?view=<模块>`。进入后按 Tab 选择控件，Enter 激活，方向键切换下拉项。点击“重新读取”会放弃本页草案。打开页面不会提交变更。集成后仅为尚未迁入的操作提供专用入口。

| 模块 | 已接入的流程 | 操作边界 |
|---|---|---|
| fabric | owner 查看单核心星形拓扑、成员与 ACL。选择成员后修改角色、监听端口、端点，生成或轮换本机密钥，按版本移除成员。添加成员可选指定 IPv4 | 非 owner 仅按 network.read 显式读取节点状态。node 参数只预选观测节点。网络列表读取前后比对 revision，拓扑连线表示期望成员关系。第四轮增加 ACL 编辑和计划预览。网络创建、应用与批量巡检仍在原版 |
| identity | 按页选择节点，查看认证模式、连接、Fence、撤销水位、最近十张证书和变更记录。发起或撤销迁移、冻结与恢复、撤销证书或节点身份、限制状态恢复 | 按节点完整 UUID 和原因确认。证书操作另绑定序列号，迁移沿用原 UUID。浏览器不代替 Agent 兑换 Grant 或确认 mTLS。配置发布与回执仍在原版 |
| enrollment | PKI 启用时为新节点创建一次性凭据，指定初始能力与有效期。查看登记结果，按 Grant ID 和原因撤销待用凭据 | 默认仅监控。注册与迁移凭据在专用区域最多显示 60 秒，支持立即隐藏。页面隐藏、重读或权限失效时清理。不要把凭据写入截图或开发记录 |
| access | 新建受限用户，逐节点配置 13 项动作，预览增减差异。viewer 仅可授予五项读权限，disabled 清空授权 | owner 不可编辑。保存完整策略携带原始 expected_version。冲突或回执不符后重新读取，不重发旧草案。出现未知授权时阻止覆盖 |
| audit | 按主体、节点、动作、结果、关键词和时间筛选，30 条分页，显式 JSON 导出最多 5000 条。录制按主体和节点查询，支持输出快照与定时文本回放 | 不渲染终端输入，不执行录制内容。保留失败与截断提示。录制清理仍在原版 |

除 Fabric 的节点只读入口外，以上管理流程均限 owner。敏感提交沿用服务端会话、授权和二次验证。授权决定与操作结果分开看。移除成员后地址隔离，仍需核对离线成员、重新预览计划、下发和验证幸存节点。换钥会立即改变节点本地密钥。不能从登记或签发结果推断连通、内核收敛或证书可用。

### 第四轮网络与账户工作台

沿用 `/admin/dashboard?view=<模块>`。下表中的网络管理和系统设置限 owner。导航按权限展示，服务端仍逐请求鉴权。

| 模块 | 操作 | 如何理解结果 |
|---|---|---|
| fabric-health | 查看网络概况、采样覆盖、巡检记录与投递摘要。选一次快照查看成员，选两次对比成员、观测和 ACL | 快照是历史记录。未采样时不能判断健康，期望规则也不能证明实际转发。页面不触发巡检 |
| alerts | 按网络筛选未确认、已确认未关闭和已关闭告警。确认时提交 last_snapshot | 确认仅表示知悉。发生版本冲突需重读，不自动重试或发送通知 |
| fabric | 手动预览计划摘要、版本、错误及警告。按源、目标和协议新增 ACL，按规则 ID 删除 | TCP/UDP 最多 32 个不同端口，ICMP 不填端口。接口不提供原子替换或 ACL 版本条件。变更后重新预览，在原版复核并下发 |
| workspace | 选定一个节点后，两侧分别选择已授权的终端、文件、Docker 或拨测工具。终端需手动连接 | 关闭或更换单侧工具只释放该侧资源。切换节点会重新建立工作区。小屏纵向排列 |
| account | 查看自己的双因素状态，使用本地密码发起绑定，再用动态码验证。可在本机切换列表密度 | 离页或隐藏清理待绑定界面。停用双因素和会话管理限 owner，不能从列表撤销当前会话 |
| settings | 查看版本和公开运行信息，确认差异后仅保存修改过的站点名称与描述 | 两个字段均公开。不会拉取可能包含密钥的完整设置，也不能在此改登录策略 |

交互约定如下。

- 当前导航项标明选中状态。工具按节点授权过滤，窄屏保留表格列名。切换目标时丢弃旧响应。
- 写入前展示作用对象和确认信息。按服务端要求通过 X-2FA-Code 传递动态码，避免进入 URL、日志或本地偏好。
- 预览、保存期望配置、下发与实际观测分别显示。出现冲突时重新读取并核对，禁止自动重放写操作。

### 集成后的导航与专用入口

- 权限刷新时保留未变的导航与键盘焦点。小屏导航支持 Escape 关闭并返回菜单按钮。普通登录、侧栏、账户安全、授权、注册和站点设置不再常驻旧控制台链接。
- 命令入口同时检查 ops 模块和 command.exec 或 command.read。仅有文件权限时直接进入文件工具。owner 的专用链接按用途显示，分别用于网络创建与下发、主动巡检、通知策略、身份配置发布及录制清理。仍需服务端授权。
- 网络拓扑、健康、告警和 Fabric 专用入口传递同一 network 参数。首次无参数时可默认选中列表首项。显式目标必须唯一、有效且存在。失效时从总览重新选择，禁止自动改用第一项。node 参数仍只预选观测节点。

### 本地构建与离线回归

使用干净检出。[获取脚本](../scripts/fetch-frontend.sh) 会优先复用已有 frontend/package.json。检查本地副本来源，不能假设已有依赖一定完整。原控制台仍需编译，Clarity 复用该锁文件的 esbuild 0.25.4、xterm 和 addon-fit。构建内含两份终端许可声明，未修改依赖锁文件。

```sh
PIEROPS_FRONTEND=clarity make hub
# 或仅构建容器镜像，不启动
docker build -f Dockerfile.hub --build-arg PIEROPS_FRONTEND=clarity -t pierops-hub:clarity-local .
```

[构建脚本](../scripts/build-frontend.sh) 先适配并构建原主题，再由 [build.mjs](../web/clarity/build.mjs) 构建独立 pierops-clarity.html，一并写入默认主题 dist.tar.zst。旧 TSX 补丁不作用于 Clarity。需支持 AbortSignal.any 等现代浏览器 API。前端测试在独立副本的父目录准备 playwright-core 1.66.1，指定本机 Chrome。可设 CLARITY_SHOTS 为已有本地目录保留模拟截图。

```sh
PIEROPS_FRONTEND=clarity make frontend
CHROME_BIN="/path/to/chrome" make clarity-check
make ui-check
node scripts/check-clarity-handoff.mjs
(cd hub && GOWORK=off go test -race -count=1 ./web/public ./web/router ./web/platform)
```

`clarity-check` 将当前源码重新生成到临时目录，逐字节比较已构建页面和主题包中的页面。前四套 Chrome 脚本在 1440 和 375 像素下拦截请求并返回模拟数据。第五套由 [Go 测试](../hub/web/router/clarity_test.go) 在独立进程使用内存 SQLite、临时指标库与未启用签发的身份服务，调用真实路由，再通过标准输入把响应交给 [浏览器脚本](../scripts/test-clarity-contract.mjs)。只允许预先列出的读取请求，检查全部 21 个响应均被页面使用。覆盖登录态、公开配置、版本、总览、双因素状态、会话、用户策略、身份、注册、审计及 Fabric。没有监听端口、真实 Agent 或外部通知。写操作、动态码验证及 WebSocket 仍须分开验证。

### 回退与待验项

三处新入口追加 legacy=1 查询参数可单次使用旧主题。完整回退使用 `PIEROPS_FRONTEND=legacy make hub` 或默认容器构建，保留同版 Hub 及主题适配。切换前还需在目标环境验证深链接、旧标签页、代理缓存、PWA、安装恢复模式和数据库兼容性。禁止单独回退到 URL 传码的终端或缺 expected_version 的编辑器。本轮候选单独打包，未部署。更改输入后须重新固定版本。

## 9. 候选冻结清单

**本轮源码固定为 `8c4163b134f4c3f182d2f96e8e23ed5f765d7642`。** 4cd65f3 的集成基线因版本与备份修复已被替代。现场范围和本批次摘要见 [Muse 实机复验任务书](acceptance/CLARITY-RC-MUSE.md)。未打标签或批准部署。以下 Git 对象用于识别输入，任一变化均需更新差异与回归结果。

| 输入 | 标识 |
|---|---|
| Hub 树 | `e6598566581a950f3c1d4f051f00dbc2829773a3` |
| Agent 树 | `06dcd6e2f339db83ddc6680ddbb569463eaccf4d` |
| web/clarity 树 | `3bda8cc18595fd2ba7c2c67440a71a4dc439c81b` |
| scripts 树 | `a46b5a663512220fa8cb332bae4f433ad53b88c8` |
| 上游主题提交 | `0321789bc1989e53df729dfc98bed2a2800c39c6` |
| 本机 Clarity HTML SHA-256 | `6ade6f843281e93f470105cef99e1e477336a64da5d312bc7d9d0f86387b6066` |

1. 在独立干净检出记录完整提交、工具链及构建参数。执行 `git rev-parse HEAD HEAD:hub HEAD:agent HEAD:web/clarity HEAD:scripts`，复核上表。使用第 8 节检查。不同平台须单独记录产物摘要。
2. 在有 Docker 的构建环境运行 `PIEROPS_FRONTEND=clarity make hub-candidate`，归档包含 web/clarity。默认 legacy，通知默认关闭。核实 Hub 清单的 frontend、镜像标签 io.pierops.frontend、完整源码提交、镜像 ID 和目标架构。使用 `python3 scripts/package-hub.py --frontend clarity --verify "$HUB_MANIFEST" --agent "$AGENT_MANIFEST"` 核对同版 Agent。旧版无前端标签的镜像不能通过新清单检查，需要重建。
3. 使用候选脚本，核对镜像标签和二进制内置版本。普通 Docker 构建未传 PIEROPS_REVISION 时可能为 unknown，不可替代候选。后续另行批准现场复验，保留登录与退出、分屏撤权、网络跨页与实际下发、旧缓存、回退、真实写入和审计证据。不得使用 HTML 摘要代替镜像或 Agent 摘要。

### 历史后端候选与待复验差异

当时的运行时固定为 0964f77，Hub Git tree 为 `47953859ee9ffdd91b82afb6c7f45694391ba00e`，Agent Git tree 为 `06dcd6e2f339db83ddc6680ddbb569463eaccf4d`。这些是源码对象，不是镜像摘要。第四轮交接提交单独记录，不改运行时，不创建标签。后续前端集成会改变交付物，需要重新固定候选。

```sh
git rev-parse 0964f775f3ae2cb94d478f995e82b47c78106abe:hub 0964f775f3ae2cb94d478f995e82b47c78106abe:agent
git diff --stat dcccca4f4144ab1a30c5a7b9c855b7cfe2aa22e8 0964f775f3ae2cb94d478f995e82b47c78106abe -- hub agent scripts Makefile Dockerfile.hub
```

[旧 RC1.1 任务书](acceptance/RC1.1-MUSE.md) 仍对应 dcccca4。以下是其后新增的待复验差异，**没有任何一行据此视为已验收**。旧任务书中的断线、Fabric C2 独立代理计数、恢复演练和清理等范围仍需单独保留。

| 版本差异 | 冻结前另行验证 | 最少证据 |
|---|---|---|
| a47765f 登录和会话 | 真实 HTTPS 反代下三入口、双因素、限流、退出、按管理句柄撤销，旧缓存更新 | 状态码、Cookie 属性、撤销前后结果，禁止记录值 |
| 75c4867 公开范围 | 访客与登录 owner 公开预览一致。隐藏、删除、跨来源任务覆盖 REST、RPC、WS | 虚构别名集合、数量与拒绝结果 |
| 5263bd7 终端 | 同源准备与升级、超时、重复消费、跨会话拒绝、重连、撤权断开及录制 | 脱敏时序、状态及录制结果。代理日志不得留查询串 |
| 08e3fbf 工作台 | 四角色与节点动作组合、心跳过期、密钥不匹配、无权深链接、迟到响应 | 入口与后端结果对照，确认无资源字段串读 |
| c95ba0e 私有历史 | 隔离旧库升级 private_history_after，核对保留档位、任务变更、两来源和混合越权 | 升级前后计数、UTC 桶、空值原因与拒绝码 |
| 0964f77 策略版本 | 隔离旧库升级 policy_version，双编辑者 REST / RPC 冲突、故障回滚、停用撤销 | 单次成功、409 或 -32045、最终版本与变更审计数 |

**放行前仍缺** 新候选的独立构建与摘要、目标架构清单、真实浏览器与部署环境复验、数据库升级及回退证据、负责人批准。Agent 源码与 dcccca4 相同也不能沿用旧二进制的验证结论。[DEVLOG](DEVLOG.md) 171–176 仅提供开发侧记录。若契约、数据库、主题或候选 SHA 变化，重新列差异和受影响用例。未批准前保持开发分支，不派发现场任务。
