# PierOps P10.4 · mTLS Transport

执行者：Codex。P10.3 收尾基线 `0396943` 的 [CI Run #37](https://github.com/realLeoKnox/pierops/actions/runs/46154602185) 三项通过后开始开发。最终代码 `a7363b4` 的 [CI Run #40](https://github.com/realLeoKnox/pierops/actions/runs/46171426707) 三项全部通过。本文描述实际代码；最终验证、限制与提交见 [P10.4 交接报告](P10.4-HANDOFF.md)。没有在正式 VPS 启用服务，也不构成生产安全认证。

## Listener 与信任关系

```mermaid
flowchart LR
  Admin[Owner 浏览器] -->|管理 HTTPS| Web[普通管理 Listener]
  Enroll[Agent enroll] -->|可信 HTTPS + 一次性凭证| Web
  Agent[正式 Agent] -->|直连 / TCP passthrough · TLS 1.3 mTLS| Machine[独立机器 Listener]
  Machine --> Identity[ClientAuth 链 + 登记 + 独立账本 + 模式]
  Identity --> Authorization[RBAC / Ed25519 票据 / 本地策略 / Net-helper]
```

普通管理入口暴露 Enrollment 和 Identity Center；独立机器入口只注册身份确认、续期、Agent v2 RPC、terminal 和 transfer。没有管理、静态网页、通用 RPC2 或插件路由；机器帧不交给插件 hook。注册和机器端口可以使用不同 hostname，Agent 的运行 endpoint 必须指向机器端口。

服务端 TLS 使用独立 **ServerAuth** 证书与可信 Server CA（主机名/IP SAN 验证）；节点使用两级 Ed25519 **ClientAuth** CA、固定 Trust Domain 与 UUID URI SAN。ClientAuth 根不能自动进入 ServerAuth 信任池，双方均拒绝两类 CA/证书层级混用。离线 Root 私钥不放入 Hub。Hub 票据 Ed25519 密钥、节点 TLS 密钥、WireGuard X25519 密钥分别管理。

环境配置全部缺省时 mTLS 禁用；不完整、错误或静态兼容 PKI 配置拒绝启动，不静默降级：

| 变量 | 用途 |
| --- | --- |
| `PIEROPS_PKI_DIR` | 经过审核的在线 PKI 目录，含 Generation、在线 Issuer 和独立撤销账本 |
| `PIEROPS_PKI_TRUST_DOMAIN` | 默认 `pierops.internal`，与原身份一致 |
| `PIEROPS_MTLS_LISTEN` | 显式独立监听地址，例如 `0.0.0.0:25775` |
| `PIEROPS_MTLS_SERVER_CERT` | 独立 ServerAuth 服务端证书链 |
| `PIEROPS_MTLS_SERVER_KEY` | 服务端私钥，0600、安全所有权与路径 |
| `PIEROPS_MTLS_SERVER_CA` | 可选，校验服务端证书配置的独立根；未设用系统根 |
| `PIEROPS_IDENTITY_STATE_DIR` | 默认 `./data/pierops-identity`；数据库之外的认证 fence 与运行锁 |

两个 Listener 均在启动时绑定；机器绑定失败不会留下只运行普通端口的半启动服务。TLS 固定 1.3、强制客户端证书、关闭 Session Tickets 与恢复会话，使用 HTTP/1.1。当前为 **Unix、单 Hub** 模式；同身份状态目录的运行锁拒绝第二个 Hub，不宣称多副本 HA。

## 机器上下文与通道覆盖

身份来自被 Hub 跟踪的真实 TLS 连接及其验证链，不能由 Header、Token、JSON UUID 或 URL 参数构造。校验完整链、ClientAuth EKU/Key Usage、算法/时间、UUID/domain、实际 Issuing CA、完整 DER 指纹、正向登记、节点/证书状态、CA 白名单与独立撤销账本。密码学链有效但没有登记也拒绝。

已统一正式 Agent 的监控 WSS、HTTP report/pull、基础信息、任务结果、文件元数据及二进制流、terminal WSS、Docker/Fabric 请求和结果。操作目标、请求 ID、会话和结果继续绑定证书身份；跨节点结果与即使持有正确一次性 transfer_token 的跨节点请求仍被拒绝。机器端口不接受 Legacy Token 或 Authorization 凭证。

Agent 显式设置 `--auth-mode mtls --identity-dir <私有身份目录>`；`--endpoint` 为机器 HTTPS origin，私有 Server CA 可通过 `--server-ca-cert` 配置，否则使用系统 ServerAuth 根。UUID、Hub 票据公钥从完整验证的身份 Generation 读取；显式配置冲突拒绝。禁止 URL userinfo/query/fragment/path 歧义、HTTP/WS 明文、重定向、旧 Token、自动发现及 TLS bypass。服务端必须实际请求客户端证书。传输缺失/失败/证书过期均不自动回退。

```sh
./bin/pierops-agent --auth-mode mtls \
  --endpoint https://machine.example.invalid:25775 \
  --identity-dir /var/lib/pierops-agent/identity \
  --server-ca-cert /etc/pierops/server-ca.crt \
  --disable-auto-update
```

此示例保持本地运维能力默认关闭。开启能力仍需本机明确配置受限目录/非 root 执行账户；远程文件允许目录不得与身份目录交叠。外部网络探测、Docker Unix socket 和 Net-helper 不携带节点 TLS 身份。

## 自动续期与 Generation

默认节点证书 72 小时；Agent 在生命周期 45%–55% 的稳定随机时点主动续期（随机证书序列号派生抖动，重启不拖延），失败采用有界随机指数退避，临近过期缩短重试。Hub 首次接受时间为生命周期 40% 后；一个节点只允许一个有效待确认候选，最小签发间隔为生命周期四分之一、上限六小时、下限十五秒。所有请求时间由服务器指定，JSON 不接受调用方 Now。

```mermaid
sequenceDiagram
  participant A as Agent 当前有效身份
  participant S as 本机安全身份存储
  participant H as Hub 机器 Listener
  A->>S: 新 Ed25519 私钥 + CSR + 原 request_id 检查点
  A->>H: 当前 mTLS 身份 + 续期 CSR
  H->>H: 校验身份/配额；签发、登记、续期记录、审计同事务
  H-->>A: 新证书与实际签发链（无私钥）
  A->>S: 完整验证；持久化响应和候选 Generation
  A->>H: 用新证书连接并确认
  H->>H: 独立 fence 写旧序列号截止；确认事务
  H-->>A: UUID / 新序列号 / mtls_only 确认
  A->>S: CAS 检查原 Generation，原子切换活动指针
  A->>A: 关闭旧 HTTP/WSS，重新建立连接
  H->>H: 最多 5 分钟后独立账本撤销旧证书、关闭旧连接
  A->>S: 六分钟后清除退役密钥及孤立 Generation 中相同密钥副本
```

本地状态为 prepared → response_received → candidate Generation → confirmed → active pointer → retired key cleanup。0700 私有目录、0600 文件、所有权/祖先目录/符号链接验证、`os.Root` 固定 IO、进程锁、逐文件与目录 fsync；不能用文件权限替代宿主安全。旧 Generation 的公开证书和元数据保留，私钥删除后不能再加载为完整身份。文件删除不承诺 SSD/快照中的物理擦除，备份应加密并按生命周期销毁。

请求未到达或响应丢失时复用原请求、CSR、新密钥与旧序列号，Hub 返回原已登记证书，不重复签发。候选写入/连接/确认失败不提前切换活动指针；已经持久化的候选可在重启后继续。活动指针已切换但清理未完成也可幂等恢复。已完整保存的新证书仍有效时，可以在旧证书过期后用**新证书**恢复确认；没有有效候选时过期即拒绝，旧 Token 不能续期。续期不能自动改变 Hub 票据公钥；其变更继续使用单独受控流程。

CA 轮换时使用当前完整 PKI Generation 签发；恢复按原证书实际 Issuing CA 取链并重新验证，只接受 active/overlap。旧 CA 退役或撤销后，不能用它恢复或认证，即使证书尚未到期。显式撤销/过期的未确认候选可以在后续已授权身份恢复后释放签发槽位，并留下审计；有效未知候选不会被静默覆盖。

## 长连接与撤权生效时点

连接在证书 NotAfter 有独立截止定时器；后台每秒重验证书/节点/CA/模式并关闭失效 TCP/WSS。冻结、模式切换、管理证书撤销还主动关闭关联连接，清理新鲜能力、未执行队列、待处理请求、文件流和终端会话。续期只退役旧序列号，不撤销新证书。

敏感派发与结果处理在本机认证模式读锁及 PKI 共享进程锁内重新授权；模式/撤销更新取得对应排他锁，因此已经开始的有界派发先结束，撤权提交后新的派发拒绝。长轮询等待不占用授权读锁；活跃流通过连接撤销中断。后台断连有调度与网络延迟，不承诺所有远端在零毫秒内停止。

已经送达、开始执行的操作不能保证远程收回，继续由短期 Ed25519 票据、nonce、session epoch、本地策略限制。**mTLS 是控制面撤权；WireGuard Peer 是数据平面撤权。**两者不隐式联动。

## Legacy 迁移与 Identity Center

Owner 访问 `/api/admin/identity/ui`，选择原节点、输入完整原 UUID 与原因、按现有策略完成二次验证，创建绑定已有 Client.UUID 的一次性迁移 Grant。不能通过公开 Agent DTO 指定任意既有 UUID。通过可信管理 HTTPS 的 `agent enroll --token-stdin` 在新的私有身份目录完成兑换，然后切换该节点本机运行配置为 mTLS（去掉旧 Token/自动发现/TLS bypass）。

模式为 legacy → migration_pending → mtls_only；suspended 和 revoked 拒绝认证。迁移前和 pending 阶段 Legacy 只允许监控/诊断/迁移，**敏感运维不再通过 Legacy 派发**。原 UUID、历史监控、分组、授权、Fabric 成员关系不重建。首次新证书确认事务提交后旧 Token 失效、旧 Legacy 连接关闭；不批量修改正式节点 Token，数据库旧列只是兼容存储，不用于新模式认证。新节点只在首次确认时创建原分配 UUID 的监控行，重复确认不会重复创建节点。

Identity Center 分页列出节点模式、真实连接方式、完整证书指纹/CA、签发/有效期/剩余时长、最近成功续期、Grant 状态及机器/PKI/注册三类审计。创建迁移、撤销未用 Grant、冻结已确认身份、仅恢复 mTLS、撤销证书、永久撤销身份和限制状态恢复均需 owner、同源 JSON、防误操作 UUID 确认、原因及现有敏感验证。查询不返回 Token、凭证摘要或密钥；迁移凭证只在创建响应中显示一次，可立即清除，不写浏览器持久存储。

## 故障与灾难恢复

| 故障 | 处理与安全边界 |
| --- | --- |
| 未使用 Grant 过期/取消 | Owner 撤销未使用 Grant，再为原节点创建新的迁移 Grant，历史不删除 |
| 兑换结果未知 | 同一目录、原凭证/CSR/request_id 重试；消费后按原恢复窗口和签名证明取回原证书 |
| 已消费且恢复窗口结束，尚未确认 | Owner 撤销已签发的那张证书，再为原节点重建迁移 Grant；旧本地目录保留供审查，新注册使用新的空私有目录，不能覆盖原成功身份 |
| 续期响应/指针提交失败 | 保留同一 pending_rotation 和 Generation，恢复原候选；旧证书有效期间可继续使用原身份，不能依靠过期证书重新签发 |
| 已确认身份冻结 | Owner 显式恢复，仅在仍有有效、登记且未撤销证书时回到 mtls_only，不恢复 Token |
| 永久撤销 | 不能恢复该身份；新身份需新的受控注册与授权，不改动 Fabric Peer 来冒充撤权 |
| 全部本地有效密钥/证书丢失或过期 | 拒绝运行和自动续期；可恢复仍有效且未撤销的完整受保护备份。P10.4 没有基于旧 Token 的重置或同 UUID 自动灾难恢复安装器；其他重置须另行审查，不能手改数据库/删除 fence 绕过 |
| 恢复旧 SQLite | 同时核对**当前独立** PKI 撤销账本、水位及认证 fence；不一致时拒绝，owner 只可将 fence 的限制状态同步回数据库；不能一起回滚独立账本 |
| 账本/marker/权限损坏 | 拒绝加载；从经核实的完整备份恢复，不能删除 marker 初始化空账本 |

`PIEROPS_IDENTITY_STATE_DIR` 不随数据库或 PKI Generation 回滚，旧序列号重叠截止也在该独立 fence 中；SQLite 恢复不能延长重叠或恢复旧 Token。PKI 外部撤销账本及水位独立持久化，CA Generation 只有单一活动指针。备份必须分别保护这些状态及在线 Issuer；离线 Root 私钥独立保管。宿主 root/同 UID 同时回滚全部状态、时钟或替换程序超出本地文件隔离保证；没有外部单调硬件时钟或远程不可变账本的承诺。

## Docker、直连与 TCP passthrough

基于已有 `Dockerfile.hub`/`compose.yaml`，新增 [mTLS Compose overlay](../deploy/mtls/compose.yaml) 与 [仅路径示例](../deploy/mtls/env.example)。它们不会生成 CA，也不默认启用服务。管理端口与机器端口分开，默认仅发布 localhost，需操作者明确选择可达监听地址。在线 PKI 目录需可持久写入独立撤销账本；Server TLS 目录只读；认证 fence 保存在持久数据卷。

1. 使用已有离线 PKI 流程准备在线目录，Root 私钥不进入 Hub 挂载。另行准备与 ClientAuth CA 完全独立的 ServerAuth 证书、私钥和根，服务器 hostname/IP 必须在 SAN。
2. 核实镜像服务账号 UID/GID，目录 0700、私钥 0600，文件为 root 或服务账号所有、服务账号具有实际读取/写入所需权限。不要用 chmod 777 解决挂载错误；宿主路径的所有父目录也要满足安全边界。
3. 将 `env.example` 复制为已忽略的 `deploy/mtls/.env`，只填写路径、地址和信任域；不写入原始凭证或私钥。准备好目录后先审查渲染配置：

```sh
docker compose --env-file deploy/mtls/.env \
  -f compose.yaml -f deploy/mtls/compose.yaml config
# 经操作者核实后，才在其隔离测试机执行：
docker compose --env-file deploy/mtls/.env \
  -f compose.yaml -f deploy/mtls/compose.yaml up -d --build
```

直连或四层 TCP 转发必须让 Agent 与 Hub 本身完成 TLS；TCP passthrough 不终止 TLS、不伪造客户端证书 Header，后端机器端口只允许该网络路径或所需测试来源。普通 HTTP 反代/CDN 终止 TLS 不属于端到端 mTLS，不能用 X-Forwarded-* 或证书 Header 替代。管理 HTTPS 可以由可信反代终止，受信代理必须显式配置；这不赋予其机器身份代理权限。

本轮本机 Docker 引擎未运行；Compose 叠加配置静态渲染通过，未宣称镜像/容器/生产反代运行已验收。

## 测试与 P10.5 对接边界

动态 Server/Client CA、真实 TLS 1.3 Listener、实际业务路由与独立编译的正式 Agent（含 race）覆盖 HTTPS 注册、监控、自动换钥续期/确认/重连、签名文件调用；另有真实已登记 transfer 的跨节点攻击测试、到期/证书/节点/CA 撤销断连、数据库恢复防降级、CA overlap 与恢复、续期丢包及写盘故障测试。Hub 使用真实服务/路由监听器，不冒充完整生产 Hub CLI/VPS 部署。Identity Center 的桌面和手机浏览器检查使用合成数据，权限边界由实际 Go 路由测试验证。

P10.5 可读取已验证机器上下文和同 UUID 身份，新增签名期望配置须绑定节点 UUID、修订号、有效期与 Hub 签名密钥；不得用证书认证替代操作票据、本地策略或 Net-helper 校验，不得远程扩大本地能力。运行身份目录只由本地安全存储管理。未实现期望配置下发、自动安装器、生产 CA、HA、全局时钟回滚防护或同 UID 进程隔离。**本阶段完成后停止推进，等待独立审查后再决定 P10.5 准入。**

## RC1.1 身份中心与恢复检查

身份中心按页检查 PKI 撤销账本和数据库水位，每个节点单独核对认证模式与外部 Fence。`fence_ok` 表示后者，`revocation_watermark_ok` 表示前者，`integrity_ok` 要求两项同时通过。两项均正常仍需核实证书状态、当前连接及实际认证。全局水位异常时，节点可保留原认证模式，不能仅凭模式判断可用。

在隔离恢复副本复验 R8 时，比较数据库落后、账本落后和既有非零水位但账本缺失三种情况。预期列表提示一致性异常，新建注册 Grant 返回 503，迁移申请按管理接口返回 409，均不新增待兑换记录。已有凭证在签发时仍要独立核对水位。不允许为使检查通过重置水位、删除账本或覆盖正式库。恢复一致备份后，再分别验证新建、兑换和身份确认。
