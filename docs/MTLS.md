# PierOps mTLS Transport（P10.4，开发中）

执行者：Codex。P10.3 收尾基线为 `0396943`，远端 [CI Run #37](https://github.com/realLeoKnox/pierops/actions/runs/46154602185) 三项任务通过后开始本阶段。

## 当前实现与边界

`hub/internal/machine` 已实现持久化认证模式、独立认证 fence、机器审计、PKI/认证模式联合校验及只向限制方向的显式数据库恢复。已实现并接入 Hub 独立 mTLS Listener、统一机器上下文、内部迁移 Grant 与首次确认事务、HTTP/WSS 入口及连接撤权。Agent 统一 mTLS Transport 与正式 Agent 进程的注册/监控/签名文件调用联调也已实现；自动续期、Identity Center 和扩展故障联调仍在开发，不能将本节的 Hub 侧测试视为完整阶段验收。此文档后续随实际代码、测试和 DEVLOG 更新，不能作为当前生产可用声明。

## 认证模式与恢复边界

模式为 `legacy`、`migration_pending`、`mtls_only`、`suspended`、`revoked`。旧认证只允许 legacy/migration_pending；冻结和永久撤销拒绝，mtls_only 不允许自动返回旧认证。

`PIEROPS_IDENTITY_STATE_DIR`（默认 `./data/pierops-identity`）单独持久化，不属于 SQLite 备份或 PKI Generation。目录必须仅服务账户可访问，内部含 `layout-v1`、`.fence.lock`、`auth-fence.json`。文件 0600、目录 0700；跨进程变更串行化，文件与父目录 fsync。受限制的节点状态先写 fence，后提交 SQLite。若数据库提交失败或恢复了旧快照，二者不一致时拒绝认证；管理员只可将 fence 中的限制状态恢复到数据库，不能据此恢复旧 Token。

账本丢失、损坏、权限异常时拒绝认证。首次初始化在 marker 与账本提交之间中断也拒绝启动，需由管理员核实并恢复完整状态；不能删除 marker 或复制旧数据库来解除限制。宿主 root/同 UID 攻击者同时回滚数据库及全部独立状态仍超出该文件隔离保证，应保护宿主账号、备份与存储权限。

永久撤销不能通过状态恢复接口转回旧认证。机器身份状态与用户 RBAC、Ed25519 操作票据、本地策略及 Net-helper 授权分别校验。控制面身份撤权不会修改 WireGuard 数据平面。

## 首次确认与受控迁移（服务与机器确认路由已实现，管理 UI 待接入）

既有节点的迁移 Grant 由管理员服务在同一 SQLite 事务中从已有 `Client.UUID` 绑定；Agent HTTP schema 没有指定目标 UUID 的入口。模式切为 migration_pending，原 Token 暂保留监控身份。兑换仍验证原 Grant/CSR，机器待确认状态、证书签发登记、Grant 消费和机器审计处于同一事务。首次确认从证书取得 UUID，重新验证完整 PKI 登记后写入不可逆 mtls_only fence 并提交模式；不更新既有 Client 行，不重建 UUID，因此既有分组、授权和 Fabric 关联保持原标识。

新注册节点只在首次确认时创建原分配 UUID 的监控行。为兼容旧数据库的非空唯一 Token 列，行内保存随机不可用占位值，不返回 Agent；认证仍由模式与客户端证书决定。重复确认幂等，未获迁移 Grant 的普通登记证书不能接管已有 Legacy 节点。P10.3 已登记、尚无认证模式行的新节点可用原证书确认，前提是没有抢占已有监控行。

迁移 Grant 可在撤销或过期后重新授权；保留各次 Grant 记录和审计。因此旧 NodeUUID 唯一索引迁移为非唯一查询索引，Grant ID/凭证摘要继续唯一，单次兑换 CAS 不变。同一节点并发迁移只允许一份有效意图。已消费而未完成的迁移应首先用原密钥恢复；若需改用新密钥，管理员必须先撤销原签发证书，不能静默换钥。

确认时若 fence 已写、SQLite 失败，会拒绝旧认证及不一致的新认证；管理员执行限制方向的状态恢复后，原证书再次确认可完成未完成的监控行创建，不生成新身份。

## Hub 独立监听器与信任用途

显式同时配置 `PIEROPS_MTLS_LISTEN`、`PIEROPS_MTLS_SERVER_CERT`、`PIEROPS_MTLS_SERVER_KEY` 才启用；全部缺省时禁用，部分配置拒绝启动。私有 HTTPS CA 可额外用 `PIEROPS_MTLS_SERVER_CA` 指定，否则用系统 ServerAuth 根。私钥要求 0600、常规文件、可信所有者与路径。服务端证书必须专用 ServerAuth，完整验证到独立 Server CA，不能共享机器 ClientAuth 根或 Issuer。Hub 不生成服务端或生产 CA。

Hub 自身终止 TLS，只允许 TLS 1.3、RequireAndVerifyClientCert，首版仅 HTTP/1.1，禁用 Session Tickets 并拒绝恢复会话。每次握手从完整活动 PKI Generation 选取 Client CA，握手后每个请求仍复验完整登记、DER 指纹、有效期、身份/证书/CA 状态与独立认证模式。客户端证书 Header、API Key、cookie、自报 UUID 均不能构建或覆盖机器上下文。

只接受直连或原样 TCP/TLS passthrough。CDN/HTTP 代理终止 TLS 后添加证书 Header 不构成端到端机器认证，专用入口不接受该模式。机器路由不套普通插件 HTTP hook，也绕过全局插件 WebSocket frame hook；仍保留业务票据、本地策略、Net-helper 校验和审计。正常 Web/Enrollment HTTPS 继续使用独立管理入口。

机器入口仅包含：`POST /api/agent/identity/confirm`、`GET/POST /api/clients/v2/rpc`、`GET/POST /api/clients/transfer/:id`、`GET /api/clients/terminal`。管理、静态前端、插件、通用 `/api/rpc2`、Enrollment 签发路由均未注册。未确认身份只允许确认，不获得业务通道。后续续期路由将按实际完成情况追加。

## 授权与连接生命周期

真实 TLS 连接由固定的连接描述符建立上下文，证书 URI SAN 决定 UUID；HTTP 与 WebSocket 消息不能以报告、结果、基础信息中的 UUID 改写。错误目标被明确拒绝，文件/Docker/Fabric 结果继续绑定 request_id 与实际节点，命令结果要求真实存在的该节点任务行。

Legacy 节点保留监控、心跳、探测和受控迁移；不再因为上报了能力就获得敏感运维票据。原 Token 查询统一经过持久模式/fence 检查，mtls_only、冻结或撤销后旧 Token 拒绝；不将原 Token 回显为身份 UUID，凭证查询关闭 SQL 参数日志。普通管理监听器的 Agent 文件流及终端路由要求机器上下文。受限账户原有 RBAC、Ed25519 票据与 Agent 能力校验继续执行。

证书 NotAfter 直接设置连接关闭计时器；另外每秒检查连接及控制身份的当前 PKI/模式，撤销/冻结/CA 撤销时关闭底层连接并清除能力、未执行队列和等待中的文件/Docker/Fabric 调用。检测间隔不是高负载下的一秒硬实时承诺。文件流不长期占据授权锁，已经进行的流由底层连接关闭终止；后续分片重新认证。管理员冻结/撤销同时清理相关终端和传输。控制面撤权不操作 WireGuard Peer，数据面撤权仍是独立动作。

有界派发及结果处理持有机器模式屏障与 PKI 共享锁；撤销提交后不能再进入新的受保护派发。长轮询等待不持锁，返回事件前重新验证。mTLS WebSocket 写入限制十秒，关闭底层 socket 可打断阻塞写，不能让写互斥锁阻止撤权。已经送达、开始执行的票据仍受短有效期、nonce、session epoch 与本地策略限制，远程撤销不保证撤回。

首版为 Unix 单 Hub 运行模型；独立运行锁拒绝两个 Hub 共同使用同一身份状态目录。内部服务实例测试不等价于支持多 Hub 高可用；Hub/Agent 模块仍独立。

## 当前验证证据

使用临时内存生成的独立 Server CA、Client CA、真实 TLS 1.3 HTTP/WSS 监听器测试：强制客户端证书、错误 Client/Server CA、错误主机名、TLS 1.2 降级、未登记证书、伪造证书 Header、越权 UUID、无管理/插件/Enrollment 路由、Session Tickets 禁用、专用 WSS 绕过插件 frame hook、证书到期/撤销、节点撤销/冻结及 CA 撤销主动断连。另有阻塞写可被关闭打断、无机器授权的能力报告不能控制、跨节点任务结果拒绝等回归。

这些是 Hub 实际路由与 TLS 客户端测试；正式 Agent Transport/续期和完整 Hub + Agent 集成尚未交付，不声称 VPS 或生产安全验收通过。

## Agent 正式传输模式

`auth_mode` / `AGENT_AUTH_MODE` / `--auth-mode` 明确选择 legacy 或 mtls，不自动切换。mTLS 使用 `identity_dir`（`--identity-dir`）的活动不可变身份；`endpoint` 必须指向独立机器监听器的纯 HTTPS origin，不能误用管理注册端点。`server_ca_cert`（`--server-ca-cert`）只用于验证 Hub HTTPS，默认系统 ServerAuth 根；不加入注册返回的 ClientAuth 根。两种根及身份文件作用保持分离。

mTLS 模式拒绝同时配置旧 Token、AutoDiscovery 或跳过 TLS 校验。启动重验本地完整身份、CSR/密钥/UUID/domain/证书链/票据公钥绑定，并用真实客户端证书确认；失败即停止，过期身份不换钥或降级。除主机名与 Server CA 验证外，服务端必须请求客户端证书，否则普通 HTTPS 服务也不被视为机器 Hub。

监控 WSS、POST 上报/pull、基础信息、文件结果和二进制流、终端 WSS、命令/Docker/Fabric 结果全部使用统一 Transport。所有重定向拒绝，HTTP 目标必须等于配置 origin；禁止向其他目标发送节点请求，WS 明文拨号拒绝，传输缺失时显式失败。mTLS URL 不包含旧 Token，文件操作的一次性 transfer_token 仍独立绑定节点与 request_id。外部网络探测、Docker Unix socket 和本机 Net-helper 不携带节点 TLS 身份。

本地运维能力继续默认关闭，运行身份配置不能被远程更改。开启文件能力时，允许目录不得覆盖或位于 TLS 身份私钥目录内。任意命令/终端依旧按配置的非 root 系统身份执行，不是进程沙箱；与 Agent 同 UID 的任意本机进程不在文件隔离承诺内。

独立编译正式 Agent（含 race）并运行其真实 `enroll` 与正常监控进程的集成用例已验证：可信 HTTPS 注册 → 安全身份落盘 → TLS 1.3 首次确认 → WSS 监控和真实能力 → Hub 签发 Ed25519 文件票据 → Agent 本地目录校验 → mTLS 文件结果回传。测试只用临时数据库、CA、目录和最小子进程环境，未连接 VPS；Hub 部分使用实际业务服务/路由监听器，不冒充完整生产 Hub CLI/反向代理部署验收。
