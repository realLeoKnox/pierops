# PierOps RC1 R2–R5 实机测试 API 操作手册

> 基线：本地仓库 `~/workspace/pierops-rc1-929e07d/repo`，HEAD `929e07d`（已核）。
> 来源：`docs/ACCESS.md`、`docs/AGENT-POLICY.md`，及 hub/agent 代码（路由 `hub/web/router/router.go`、授权 `hub/internal/access/`、ops/docker 前端 JS、terminal/filemanager/docker handler、agent `cmd/flags`+`cmd/root.go`）。
> 本手册为只读调研，未连接任何服务器。下文 `$HUB` = Hub 基址（如 `https://hub.example.invalid`），`$NODE` = 节点 UUID，`$USER_UUID` = 受限账户 UUID。所有示例密码/验证码均为占位符，实机时自行替换且**不得写入证据日志**。

## 0. 通用约定（先读这一节，后面各节不再重复）

### 0.1 认证（二选一）

| 方式 | 用法 | 身份 |
|---|---|---|
| 登录 cookie | `POST /api/login`，`Content-Type: application/json`，body `{"username":"...","password":"...","2fa_code":"123456"}`（账号未启用 2FA 时 `2fa_code` 可省略/为空）。成功返回 `{status:"success",data:{"set-cookie":{session_token:...}}}` 并 `Set-Cookie: session_token=...; Path=/; HttpOnly; SameSite=Lax`（HTTPS 时带 Secure），有效期 30 天。后续请求带该 cookie。`disabled` 账号登录直接 401。 | 该用户本人（owner/operator/viewer） |
| 全局 API Key | 请求头 `Authorization: Bearer <key>`（key 长度须 ≥12 才被认作 owner 凭据） | **owner**（无受限 API Key；豁免敏感操作 2FA） |

- 测 RBAC 拒绝行为时必须用 operator/viewer 的 cookie；API Key 永远是 owner，测不出拒绝。
- `GET /api/admin/access/self`：受限用户返回 `{user:{uuid,username,access_role},grants:[{client_uuid,action}]}`；API Key/internal 只返回 `{role:"owner"}`（无 grants）。ops/docker 页靠它决定显隐。
- `GET /api/admin/client/list`：受限用户只返回其有 `node.read` 的节点（且 token/remark 被清空）。**所以要在 ops/docker UI 里选到节点，grants 必须含该节点的 `node.read`**；直接调 API 则不依赖它。

### 0.2 CSRF / 同源校验（`security.RequireAdminMutation` + `CheckBrowserMutation`）

`/api/admin/*` 的非 GET/HEAD/OPTIONS 请求、以及 `POST /api/rpc2` 的用户会话请求，都过此校验，失败返回 **403 空体**：

1. `Sec-Fetch-Site: cross-site` → 直接 403。
2. 带 `Origin` 头时：Origin 的 host 必须与请求 Host 完全一致，scheme 须为 https（或请求本身是 http 时可用 http）；否则 403。
3. **不带 `Origin` 时**：须满足其一——`Content-Type: application/json`、或请求头 `X-Requested-With: PierOps`、或 API Key 请求；否则 403。

实机 curl 要点：JSON 请求带 `Content-Type: application/json` 即可；**文件上传 chunk 是裸字节流（非 JSON），curl 时必须加 `-H 'X-Requested-With: PierOps'`**（或同源 Origin），否则在进 handler 前就被 403。浏览器同源 fetch 自动满足。

### 0.3 敏感操作 2FA（step-up）

- 仅当**该账号已启用 TOTP** 时才要求；未启用 2FA 的账号直接放行；API Key 豁免。
- 传码方式（任一，推荐第一种）：请求头 `X-2FA-Code: 123456`；或 `X-Two-Factor-Code`；或 query `?2fa_code=`/`two_factor_code`/`otp`；或 JSON body 字段 `2fa_code`/`two_factor_code`/`otp`；直连 RPC 时也可放 params 里的同名字段。不要把验证码写进日志（query 形式尤其）。
- 缺码/错码：REST 返回 **401**（`2FA code is required` / `Invalid 2FA code`，个别 handler 统一成 `sensitive operation verification required`）；直连 RPC 返回错误码 **-32041**。**注意顺序**：多数 handler 先做 RBAC 授权（403）、再验 2FA（401）；REST 桥路由（task/exec、access/users POST/PUT）是中间件先验 2FA 再进 RPC 授权——判读拒绝原因时看状态码区分。
- 无全局 TOTP 时间步消费账本：同一码在有效窗口内可重复用于多个敏感请求（ops 页每次操作都清空输入框，但服务端不防重放）。验收时可在一个窗口内连做多步，但别据此断言防重放。

### 0.4 响应格式与错误码

- REST 成功：`{"status":"success","data":...}`（个别为裸 JSON，如 client/list、client/:uuid、signing-key 的顶层字段）。失败：`{"status":"error","message":"..."}` + 对应 HTTP 状态。
- 权限拒绝：REST **403** `Operation not permitted`；直连 RPC（`POST /api/rpc2`，body `{"jsonrpc":"2.0","id":"1","method":"admin:...","params":{...}}`）错误码 **-32041**。经 REST 桥转发的 RPC 错误同样映射：-32041→403、-32602（InvalidParams）→400、-32044（NotFound）→404 等。
- RPC 其它码：-32602 参数无效、-32603 内部错误、-32044 未找到、-32050 Unimplemented（Agent 本地策略关/不支持）、-32051 Unavailable（离线）、-32011 超时、-32010 取消。
- 授权每次操作都重读会话/角色/grants（不缓存握手时权限）；授权审计写失败会阻止派发。`allowed` 只表示授权通过，不表示 Agent 执行成功。

### 0.5 角色与可授予动作（以代码 `hub/internal/access/access.go:Grantable` 为准）

| 动作 | viewer | operator | 说明 |
|---|---|---|---|
| `node.read` | ✓ | ✓ | 节点管理信息（隐藏 token/remark）；UI 节点列表可见性也靠它 |
| `file.read` | ✓ | ✓ | 列表/根目录/元信息/搜索/下载/预览令牌 |
| `command.read` | ✓ | ✓ | 读单节点命令结果 |
| `docker.read` | ✓ | ✓ | Docker 只读（ACCESS.md 旧文写"预留未实现"，代码已实现，以代码为准） |
| `network.read` | ✓ | ✓ | Fabric 只读（R2–R5 不涉及） |
| `terminal.open` | ✗ | ✓ | 打开/恢复终端 |
| `file.write` | ✗ | ✓ | 上传/建目录/删除/移动/复制/chmod/chown |
| `command.exec` | ✗ | ✓ | 执行命令 |
| `docker.write` | ✗ | ✓ | 容器 start/stop/restart |
| `network.interface.write` / `network.peer.write` / `network.acl.write` / `network.key.rotate` | ✗ | ✓ | Fabric 写（R2–R5 不涉及） |

- owner：全部权限 + 平台管理（`hub.manage`），不通过受限账户 API 修改。
- 节点与动作精确匹配，**不支持 `*`**（`*` 会在建号/改策略时被判 invalid grant）。
- Hub 授权与 Agent 本地策略（§6）必须**同时**允许；任一关着都拒绝。Agent 未开启对应能力/版本太旧时，Hub 侧表现为 409（终端）、403/503（Docker）、RPC -32050/-32051（文件）等，见各节。

---

## 1. 账号创建与节点动作授权（owner 操作）

管理页：`GET /api/admin/access/ui`（+`/ui.js`），**owner 专属**，受限用户访问被 403。API 如下（全部 owner-only；非 owner 调用 403/-32041）：

| 操作 | REST | 等价 RPC（POST /api/rpc2） | 2FA |
|---|---|---|---|
| 当前账户 | `GET /api/admin/access/self` | `admin:accessGetSelf` | 否（受限用户也可调） |
| 用户列表 | `GET /api/admin/access/users` → `[{uuid,username,access_role}]`（无凭据） | `admin:accessListUsers` | 否 |
| 创建受限账户 | `POST /api/admin/access/users` | `admin:accessCreateUser` | **是**（敏感） |
| 读某用户策略 | `GET /api/admin/access/users/:uuid` → `{user:{...},grants:[...]}` | `admin:accessGetPolicy`（params `uuid`） | 否 |
| 替换完整策略 | `PUT /api/admin/access/users/:uuid` | `admin:accessSetPolicy`（params `uuid,role,grants`） | **是**（敏感） |
| 授权审计 | `POST /api/admin/access/audit`，body `{"limit":100,"before":0}`（limit 默认 100、上限 200；before 为游标 ID，取 id<before） | `admin:accessGetAudit` | 否（但 CSRF 校验适用） |
| 票据公钥 | `GET /api/admin/access/signing-key` → 顶层 `{status,public_key,key_id,policy_version,ticket_version}` | — | 否 |

### 1.1 创建 operator / viewer

```http
POST /api/admin/access/users
Cookie: session_token=<owner 会话>
Content-Type: application/json
X-2FA-Code: <owner 的 TOTP，若已启用>

{
  "username": "rc1-operator",
  "password": "<12–72 字节>",
  "role": "operator",
  "grants": [
    {"client_uuid": "$NODE", "action": "node.read"},
    {"client_uuid": "$NODE", "action": "command.exec"},
    {"client_uuid": "$NODE", "action": "command.read"},
    {"client_uuid": "$NODE", "action": "terminal.open"},
    {"client_uuid": "$NODE", "action": "file.read"},
    {"client_uuid": "$NODE", "action": "file.write"},
    {"client_uuid": "$NODE", "action": "docker.read"},
    {"client_uuid": "$NODE", "action": "docker.write"}
  ]
}
```

- 成功：`{status:"success",data:{uuid:"<新用户UUID>"}}`。记下 uuid，后续改策略用。
- 约束（违反 → 400，RPC 为 -32602）：`role` 只能是 `operator`/`viewer`/`disabled`（**不能建 owner**）；username 去空白后 1–50 字节；password 12–72 字节（Argon2id 存储）；grants ≤500 条、不得重复、每条 `client_uuid` 必须是**已存在的节点 UUID**、action 必须对该 role 可授予（viewer 给 `command.exec` 等写动作 → invalid grant）；空 grants 合法（建出来无任何节点能力）。
- viewer 示例：role 改 `viewer`，grants 只放 `node.read`/`file.read`/`command.read`/`docker.read`（按测试需要取舍）。

### 1.2 替换策略 / 撤销授权 / 禁用（R3 撤销 terminal.open 也走这里）

```http
PUT /api/admin/access/users/$USER_UUID
Cookie: session_token=<owner 会话>
Content-Type: application/json
X-2FA-Code: <owner 的 TOTP，若已启用>

{"role": "operator", "grants": [ /* 完整新策略，未列出的授权即被撤销 */ ]}
```

- **整表替换**，不是增量：撤销单个动作 = 把其余 grants 原样列出、只删掉目标那条。先 `GET .../users/:uuid` 读现策略再改，避免误删。
- 成功：`{status:"success",data:null}`。策略变更与审计快照同事务落库，立即生效（终端见 §3.2 的生效时延）。
- `role:"disabled"` 时 grants 必须为 `[]`（disabled 无任何可授予动作，带 grants 会被判 invalid）；禁用会**删除该用户全部登录会话**，且其后登录被拒。
- owner 账号不可经此 API 修改（400 `owner accounts cannot be changed through this API`）；用户不存在 → 400 `user not found`。

---

## 2. R2 命令执行

页面：`GET /api/admin/ops/ui`（受限用户可开；页面按 self 的 grants 显隐文件/命令卡片，无 `command.exec` 则无命令卡）。背后接口：

### 2.1 执行：`POST /api/admin/task/exec`（= RPC `admin:exec`）

```http
POST /api/admin/task/exec
Cookie: session_token=<operator 会话>
Content-Type: application/json
X-2FA-Code: <该账号 TOTP，若已启用>

{"command": "id; hostname", "clients": ["$NODE"]}
```

- 权限：对 `clients` 中**每一个**节点都需 `command.exec`（operator 专属，viewer 永远无此动作）。敏感操作，2FA 规则见 §0.3（此路由中间件先验 2FA：已启用 2FA 的账号缺码先得 401，还没轮到 RBAC）。
- 成功：`{status:"success",data:{task_id:"<16字符>",clients:[在线节点],queued_clients:[排队节点]}}`。注意 data 里不含离线节点。
- 参数校验：command 去空白后非空、clients 非空，否则 400；clients 上限 100、不得为空字符串、不得重复（RPC 授权层校验，违反 → 403/-32041 的 invalid scope，而不是 400，注意区分）。
- 目标全离线（既不在线也不可排队）→ 400 `No clients connected`，不建任务。混合在线/离线时：任务照建，离线节点结果直接记 `Client offline!`、exit_code -1；派发瞬间因撤权/本地策略变化未发出的，记 `Operation was not dispatched: ...`、exit_code -1。
- Agent 侧前提：`enable_exec=true` + `execution_user` 为已有非 root 用户（§6）；命令以该用户身份、其主目录为 cwd、精简环境运行，**不受 file_roots 限制**。本地策略关着时 Hub 准备票据阶段即失败 → 403（PermissionDenied 带原因），且不建任务（多目标时任一目标准备失败，整个请求失败、不建任务——但注意这是派发前准备阶段，与下面批量授权拒绝是两道关）。

### 2.2 读结果：`GET /api/admin/task/:task_id/result/:uuid`（= RPC `admin:getSpecificTaskResult`，params `task_id,uuid`）

- 权限：对该节点需 `command.read`（viewer/operator 均可被授予）。**exec 与 read 是两个独立动作**：只有 exec 没 read 的账号能发命令但读不到结果（ops 页会明示"任务已提交，无结果读取权限"）；只有 read 没 exec 的 viewer 能读别人任务在该节点的结果。
- 成功：`{status:"success",data:{task_id,client,client_info,result,exit_code,finished_at,created_at}}`。未完成时 `finished_at`/`exit_code` 为 null、`result` 为空——轮询到 `finished_at` 非空为止（ops 页 800ms×20 次）。任务/结果不存在 → 404。
- 以下读接口是 **owner-only**，受限用户一律 403，不要拿来给 operator 验收：`GET /api/admin/task/all`、`GET /api/admin/task/:task_id`、`GET /api/admin/task/:task_id/result`（跨节点聚合）、`GET /api/admin/task/client/:uuid`。

### 2.3 批量目标拒绝行为（R2 重点验收项）

- 授权层对全部目标**预检**：`clients` 中任一节点无 `command.exec` → 整个请求 403（直连 RPC -32041），**不创建任务、不向任何节点发送命令**（包括有权的那个）。审计里记一条该无权节点的 denied。
- 验收方法：operator 只授节点 A 的 command.exec，发 `clients:[A,B]`（B 无权）→ 期望 403；再单独查 A 上无新任务执行痕迹（如命令用带标记的只读命令、或 owner 查 `GET /api/admin/task/all` 无新 task）。对照组：`clients:[A]` 应成功。
- viewer 发 exec（哪怕只含其有 command.read 的节点）→ 403（动作本身不可授予 viewer）。无 2FA 码的已启用账号 → 先 401，与 403 区分记录。

---

## 3. R3 终端

### 3.1 WebSocket 入口：`GET /api/admin/client/:uuid/terminal`（WS 升级）

- 权限：该节点 `terminal.open`（operator 专属）。无权 → 升级前 403 JSON。节点不存在 → 400 `Client not found`。非 WS 升级请求 → 400 `Require WebSocket upgrade`。Agent 未开启终端/需升级 M2 → **409** `节点尚未开启终端，或需要升级并配置 PierOps M2 Agent。`
- 新建会话：不带 query。已启用 2FA 的账号须带码（`X-2FA-Code` 头或 `?2fa_code=`；浏览器 WS 不能设自定义头，实机用页面/脚本时注意——上游终端页走 query 兼容形式，勿把码写进证据）。缺码/错码 → 401。
- 连接建立后服务端先发一帧 JSON `{"request_id":"<32字符>"}`，随后发文本 `等待被控端连接 waiting for agent...\n`，Agent 接上后转为双向字节流（终端输出为 binary 帧）。
- 浏览器→服务端帧约定：普通输入发 binary 或非 JSON 文本；控制帧为 JSON 文本：`{"type":"resize","cols":120,"rows":40}`、`{"type":"heartbeat"}`（被吞掉）、`{"type":"close"}`（主动关会话）。以 `{` 开头的文本帧原样转发给 Agent。
- 恢复会话：`GET /api/admin/client/:uuid/terminal?request_id=<上次的 request_id>`。仅会话属主本人（或 API Key）可恢复，且**恢复不要求新 2FA 码**（但仍查 terminal.open 授权）；request_id 不存在/不属本人/节点不符 → 404 `Terminal session not found`。断开后会话保留窗口 5 分钟。
- Agent 侧前提：`enable_terminal=true` + 非 root `execution_user`（§6）；shell 以该用户身份运行，不受 file_roots 限制。终端有录制（无法启动录制时连接会被关）。

### 3.2 撤销 terminal.open 的 API 与生效行为（R3 重点验收项）

撤销走 §1.2 的整表替换（owner 操作，带 owner 的 2FA）：

```http
PUT /api/admin/access/users/$USER_UUID
{"role":"operator","grants":[ /* 原 grants 删掉 {"client_uuid":"$NODE","action":"terminal.open"} 一条，其余保留 */ ]}
```

- 生效：运行中的终端**每次浏览器输入**都重查授权，空闲时每 **5 秒**定时重查；撤权（或会话过期/API Key 更换）后连接被关闭（suspend）。验收时：保持终端打开 → owner 撤权 → 不输入等 ≤5s 应被断开；或立即敲一个键应被断开。注意断开是 suspend 语义，5 分钟内带 request_id 重连仍会因授权检查被拒（403），不会恢复成功。
- 重新授予后需新建会话（旧 request_id 若已过保留期或被 close 则不可用）。
- 把 role 改 `disabled`（grants `[]`）效果更强：删全部登录会话，终端同样在下一次检查时断，且无法再登录。

---

## 4. R4 文件

ops 页只用了列表/预览下载/建目录/删除；完整 API 如下。读操作需 `file.read`，写操作需 `file.write`（operator 专属），写操作全部是敏感操作（2FA，§0.3）。路径必须是 file_roots 内的绝对路径；`/` 是虚拟根，列表/搜索时映射为已配置的允许目录集合。

### 4.1 列表/元信息/搜索（RPC，POST /api/rpc2，无 2FA）

| RPC 方法 | params | 权限 | 备注 |
|---|---|---|---|
| `admin:fileListRoots` | `{uuid}` | file.read | 返回允许根目录列表 |
| `admin:fileList` | `{uuid,path}` | file.read | path 必填；`path:"/"` 列虚拟根。返回条目数组（或 `{entries:[...]}`），条目含 name/path/is_dir/size 等 |
| `admin:fileStat` | `{uuid,path}` | file.read | 元信息（size/mode/owner/modified_at 等） |
| `admin:fileSearch` | `{uuid,path,query,content}` | file.read | query 必填；content=true 搜内容；超时 90s；结果上限 500 |

例：`{"jsonrpc":"2.0","id":"1","method":"admin:fileList","params":{"uuid":"$NODE","path":"/"}}`，带 operator/viewer cookie + `Content-Type: application/json`。

### 4.2 下载 / 预览（REST，file.read，无 2FA）

```http
GET /api/admin/client/$NODE/file/download?path=<URL编码的绝对路径>
```
- 返回文件字节流（支持 Range/HEAD；`inline=1` 内联展示；可选 `chunk_size`）。ops 页预览就是直接 GET 这个接口读文本。无权 → 403；path 缺失 → 400。
- 预览令牌：`GET /api/admin/client/$NODE/file/preview-token?path=...`（file.read）→ `{token,expires_in:600}`；再经公开入口 `GET /api/preview/client/$NODE/file/download?preview_token=<token>[&filename=...]` 下载（令牌绑定原身份+路径，下载时重查授权，撤权后失效；10 分钟过期）。

### 4.3 上传（REST 三段式，file.write + 2FA，每段都验）

同一入口 `POST /api/admin/client/$NODE/file/upload?operation=init|chunk|merge|cancel`（operation 缺省 = init）。每段都先查 file.write（403）再验 2FA（401）。上传会话绑定发起用户+节点，换账号续传 → 403 `upload_owner_mismatch`；会话 TTL 15 分钟；全局并发上传上限 4；单文件上限 8 GiB；chunk_size 默认 25 MiB、上限 128 MiB。

1. **init**：JSON body `{"path":"/allowed/root/file.bin","size":12345,"chunk_size":1048576}`（path 必填，size≥0；chunk_size 可省）。`size:0` 直接建空文件，返回 `{complete:true,chunk_size}`。否则返回 `{upload_id,chunk_size,chunk_count,next_offset:0,next_chunk_index:0,complete:false}`。
2. **chunk**（逐块）：`POST .../file/upload?operation=chunk&upload_id=<id>&chunk_index=<0起>`，body 为**裸字节**（长度必须恰为该块应有大小：chunk_size，末块为余数；Content-Length 不符 → 400）。也可用头 `X-Komari-Upload-ID` / `X-Komari-Chunk-Index` 代替 query。**curl 必须加 `-H 'X-Requested-With: PierOps'`**（§0.2），并带 `X-2FA-Code`。成功返回 `{received:true,chunk_index,next_offset}`。
3. **merge**：JSON body `{"upload_id":"<id>"}` → `{complete:true}`（Agent 侧提交落盘）。
4. **cancel**：`?operation=cancel&upload_id=<id>`（或 JSON body `{"upload_id":...}`）→ `{cancelled:true}`。

小文件验收可用小 chunk_size（如 1024）单块走完 init→chunk→merge，再用 §4.2 下载核对摘要。

### 4.4 建目录/删除/移动/复制/chmod/chown（RPC，file.write + 2FA）

| RPC 方法 | params | 备注 |
|---|---|---|
| `admin:fileMkdir` | `{uuid,path,mode?}` | mode 可省（八进制字符串） |
| `admin:fileDelete` | `{uuid,path}` | 删文件/目录；不能删允许根目录本身。ops 页要求手输名称确认，API 本身无确认字段 |
| `admin:fileMove` | `{uuid,source,destination}` | 不能跨两个允许根目录直接移动 |
| `admin:fileCopy` | `{uuid,source,destination}` | 保留普通权限，不保留时间戳 |
| `admin:fileChmod` | `{uuid,path,mode}` | mode 必填，限 `0000–0777` |
| `admin:fileChown` | `{uuid,path,uid?/gid?/owner?/group?}` | 至少给一个；注：AGENT-POLICY 写"远程 chown 不开放"，但 hub/agent 代码均有实现——实机以实际返回为准并记录差异 |

2FA 传法：`X-2FA-Code` 头或 params 内 `2fa_code` 字段。缺码/错码 → RPC -32041（与 RBAC 拒绝同码，靠 message 区分：`2FA code is required`/`Invalid 2FA code` vs `Operation not permitted`）。

### 4.5 file_roots 边界（验收判读）

- Agent 本地 `file_roots` 为分号分隔的绝对、已存在目录，禁止 `/` 本身（§6）。根外路径、绝对符号链接、逃出根的链接 → 拒绝（RPC 多为 -32041，message 含 `outside allowed roots` 等）。
- viewer 只有 file.read：列表/下载应成功，upload/mkdir/delete 应 403（写动作不可授予 viewer，连 grant 都建不出来）。
- Agent `enable_file_read/write` 分开开关：只开 read 时 Hub 授权给了 file.write 也会被 Agent 本地策略拒（RPC -32050 / 上传段的 transfer 错误）。

---

## 5. R5 Docker

页面：`GET /api/admin/docker/ui`（受限用户可开；节点列表同样只含 node.read 节点；无 docker.write 时隐藏启停区）。背后全是 REST（无 RPC 入口）：

### 5.1 只读（docker.read，viewer/operator 均可，无 2FA）

| 接口 | 说明 |
|---|---|
| `GET /api/admin/client/$NODE/docker/info` | Engine/API 版本、容器计数、镜像数、OS/架构等 |
| `GET /api/admin/client/$NODE/docker/containers?all=true\|false` | 容器列表（all 缺省 true；UI 默认勾选"全部"传 true）。条目含 id/short_id/names/image/state/status/ports |
| `GET /api/admin/client/$NODE/docker/containers/:id` | inspect 详情（:id 用列表给的 short_id 或完整 id） |
| `GET /api/admin/client/$NODE/docker/containers/:id/logs?tail=100&timestamps=true` | 有限日志：tail 缺省 100（Agent 侧钳制上限），返回 `{tail,bytes,truncated,output}`，输出上限 64 KiB 截断 |
| `GET /api/admin/client/$NODE/docker/containers/:id/stats` | 资源指标 |

成功均为 `{status:"success",data:...}`。无 docker.read → 403；Agent 未开 docker 读/不支持 → 503；离线 → 503；超时（25s）→ 504；容器 id 非法 → 400。

### 5.2 受控启停（docker.write，operator 专属 + 2FA + 二次确认）

```http
POST /api/admin/client/$NODE/docker/containers/<容器ID>/start
Cookie: session_token=<operator 会话>
Content-Type: application/json
X-2FA-Code: <该账号 TOTP，若已启用>

{"confirm": "<必须与路径中容器ID完全一致>", "timeout": 10, "reason": "rc1 acceptance"}
```

- `stop`/`restart` 同形（把路径末段换掉）。`confirm` 必须与路径 `:id` 精确相等，否则 400 `explicit confirmation matching container id is required`——UI 要求手输容器短 ID，API 验收时 confirm 与路径用同一个 id（都用 short_id 或都用完整 id，别混）。
- `timeout` 仅 stop/restart 时透传给 Agent（秒）；`reason` 服务端不校验、UI 收集（可省）。
- 顺序：先查 docker.write（403）→ 再验 2FA（401）→ 再校验 confirm（400）。
- 成功：`{status:"success",data:{id,action,status:"ok"|"not_modified"}}`。`not_modified` = 已处于目标状态（如对 running 容器 start）。验收须再用 §5.1 列表/inspect 复核实际状态，不能只看回执。
- 只允许 start/stop/restart；无删除/exec/拉取/创建接口（路径不存在即 404）。
- Agent 侧前提：`enable_docker_write=true`（读还需 `enable_docker_read=true`，两开关独立）+ 本机 Docker socket 可达（§6）。只开 read 没开 write 时，Hub 给了 docker.write 也会被 Agent 本地策略拒 → 403。

---

## 6. Agent 本地策略配置（agent.json）

文件位置约定：`/etc/pierops/agent.json`，启动参数 `--config /etc/pierops/agent.json`（packaging 示例与 OPERATIONS.md 均用此路径）。加载顺序：命令行默认值/参数 → 环境变量 → JSON 配置文件（**文件最后覆盖**）。能力只在启动时加载，改完必须重启 Agent；Hub 无远程改本地策略入口。`disable_auto_update` 必须为 `true`，否则 Agent 拒绝启动。

### 6.1 字段表（R2–R5 相关；JSON 字段 / 环境变量 / CLI flag）

| JSON 字段 | 环境变量 | CLI | 默认 | 说明 |
|---|---|---|---|---|
| `endpoint` | `AGENT_ENDPOINT` | `-e/--endpoint` | 空 | Hub 地址 |
| `token` | `AGENT_TOKEN` | `-t/--token` | 空 | 节点 token（legacy 模式；mTLS 模式不用） |
| `auth_mode` | `AGENT_AUTH_MODE` | `--auth-mode` | `legacy` | `legacy` 或 `mtls`，失败不降级 |
| `identity_dir` | `AGENT_IDENTITY_DIR` | `--identity-dir` | `/var/lib/pierops-agent/identity` | mTLS 身份目录（file_roots 不得与之交叠） |
| `server_ca_cert` | `AGENT_SERVER_CA_CERT` | `--server-ca-cert` | 空 | mTLS 模式 Hub HTTPS CA |
| `node_uuid` | `AGENT_NODE_UUID` | `--node-uuid` | 空 | **开任一运维能力必填**，Hub 中该节点 UUID（mTLS 时从已验证身份取，显式配置冲突则拒绝启动） |
| `hub_public_key` | `AGENT_HUB_PUBLIC_KEY` | `--hub-public-key` | 空 | **开任一运维能力必填**，`ed25519:<base64>`；从 owner 的 `GET /api/admin/access/signing-key` 的 `public_key` 或 Hub 启动日志取 |
| `disable_web_ssh` | `AGENT_DISABLE_WEB_SSH` | `--disable-web-ssh` | `false` | 远程运维**总关闭开关**：true 时下面所有能力全关；false 不自动开启任何能力 |
| `enable_exec` | `AGENT_ENABLE_EXEC` | `--enable-exec` | `false` | R2 命令 |
| `enable_terminal` | `AGENT_ENABLE_TERMINAL` | `--enable-terminal` | `false` | R3 终端 |
| `execution_user` | `AGENT_EXECUTION_USER` | `--execution-user` | 空 | 开 exec/terminal **必填**：已有非 root 用户；Agent 以 root 运行时切换 UID/GID/附加组，以普通用户运行时只能填自己；Windows 不支持受控终端/命令 |
| `enable_file_read` | `AGENT_ENABLE_FILE_READ` | `--enable-file-read` | `false` | R4 读（列表/信息/搜索/下载） |
| `enable_file_write` | `AGENT_ENABLE_FILE_WRITE` | `--enable-file-write` | `false` | R4 写（上传/建/删/移/复制/chmod） |
| `file_roots` | `AGENT_FILE_ROOTS` | `--file-roots` | 空 | 开文件读或写**必填**：分号分隔的绝对、已存在目录（如 `/srv/pierops-workspace;/srv/other`）；禁止 `/`；启动时固定为 os.Root 句柄 |
| `enable_docker_read` | `AGENT_ENABLE_DOCKER_READ` | `--enable-docker-read` | `false` | R5 只读（经本机 Docker Unix socket） |
| `enable_docker_write` | `AGENT_ENABLE_DOCKER_WRITE` | `--enable-docker-write` | `false` | R5 启停（仅 start/stop/restart） |
| `docker_socket` | `AGENT_DOCKER_SOCKET` | `--docker-socket` | `/var/run/docker.sock` | Docker Engine socket 路径 |
| `disable_auto_update` | `AGENT_DISABLE_AUTO_UPDATE` | `--disable-auto-update` | `true` | 必须 true，否则拒绝启动 |

（另有 network/fabric 相关开关 `enable_network_read/write/key_rotate`、`fabric_helper_socket`，R2–R5 不需要，保持 false/缺省。）

启动校验（不满足直接退出并报错，验收时先看 Agent 日志）：开任一能力但缺 node_uuid/hub_public_key → 报错；开文件能力但 file_roots 空 → 报错；file_roots 含不存在/非绝对/`/`/与身份目录交叠 → 报错；开 exec/terminal 但 execution_user 空/不存在/root/Agent 非 root 且不是该用户 → 报错。

### 6.2 R2–R5 全开示例（替换占位符；文件放节点本机、限读权限、不入 Git）

```json
{
  "endpoint": "https://hub.example.invalid",
  "token": "REPLACE_ON_NODE",
  "node_uuid": "REPLACE_WITH_HUB_NODE_UUID",
  "hub_public_key": "ed25519:REPLACE_WITH_HUB_PUBLIC_KEY",
  "disable_auto_update": true,
  "disable_web_ssh": false,
  "enable_exec": true,
  "enable_terminal": true,
  "execution_user": "pierops",
  "enable_file_read": true,
  "enable_file_write": true,
  "file_roots": "/srv/pierops-workspace",
  "enable_docker_read": true,
  "enable_docker_write": true,
  "docker_socket": "/var/run/docker.sock"
}
```

注意：文件读写以 **Agent 进程身份**执行（不是 execution_user）；exec/terminal 以 execution_user 执行且不受 file_roots 限制——若该用户有 sudo/docker 组/敏感文件权限，终端和命令都继承，验收账号选型时留意。Hub 只对报告 `control_policy.version=3`、node_uuid 匹配、hub 公钥指纹匹配且开启对应能力的在线 Agent 派发；票据 Ed25519 签名、90 秒单次有效，Hub 与节点时钟需同步。

---

## 7. R2–R5 验收速查（动作 × 期望）

| # | 场景 | 期望 |
|---|---|---|
| R2 | operator(command.exec+command.read@A) 对 A 执行并轮询结果 | 200 + task_id；结果 finished_at 非空、exit_code/result 正确 |
| R2 | 同上但 clients=[A,B]，B 无权 | 403，A 上无任务被创建/执行 |
| R2 | viewer(command.read@A) 对 A 执行 | 403 |
| R2 | 只有 exec 无 read 的 operator 读结果 | exec 200，读结果 403 |
| R2 | 已启用 2FA 的 operator 不带码 exec | 401（先于 RBAC） |
| R3 | operator(terminal.open@A) WS 连接、输入、resize、close | 收到 request_id 帧，shell 以 execution_user 运行 |
| R3 | 终端保持打开，owner PUT 撤 terminal.open | ≤5s（空闲）或下一次输入时断开；带 request_id 重连 403 |
| R3 | viewer / 无 terminal.open 的 operator 连终端 | 403（升级前） |
| R4 | viewer(file.read@A) fileList `/`、下载文件 | 200，内容/摘要正确 |
| R4 | viewer 尝试 upload init / fileMkdir / fileDelete | 403 |
| R4 | operator(file.write@A) upload init→chunk→merge→下载核对；mkdir；delete | 全 200，摘要一致；chunk 段记得 `X-Requested-With: PierOps`+2FA |
| R4 | 访问 file_roots 外路径 / 逃逸链接 | 拒绝（-32041 等），不返回内容 |
| R5 | viewer(docker.read@A) info/containers/inspect/logs/stats | 200 |
| R5 | viewer 或无 docker.write 的 operator POST start | 403 |
| R5 | operator(docker.write@A) stop/start/restart，confirm 与路径 id 一致，带 2FA | 200 `{status:"ok"/"not_modified"}`，且列表复核状态已变 |
| R5 | confirm 与路径 id 不一致 | 400，不执行 |
| 通用 | 受限用户访问 access/ui、task/all、users 列表 | 403 |
| 通用 | 改策略时给 viewer 塞 command.exec / 给 `*` 节点 | 400 invalid grant |

## 8. 已知文档与代码差异（判读时以代码为准，实机记录实际行为）

1. `docs/ACCESS.md` 角色表写 docker.read"预留、适配器尚未实现"、viewer 动作表未列 docker.write 等——代码已实现 docker.read/write 且可授予（viewer 只读、operator 可写）。
2. `docs/AGENT-POLICY.md` 写"远程 chown 不开放"——hub RPC 与 agent 均有 `fileChown`/`chown` 实现，实机结果为准。
3. ACCESS.md 的管理 API 表未列 `GET /api/admin/access/signing-key`，代码存在且 owner-only。
