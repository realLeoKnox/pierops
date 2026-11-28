# PierOps Node Enrollment 协议与安全设计（P10.3）

> 对应规划基线：[PierOps Identity 开发规划书](IDENTITY-ROADMAP.md)（`PO-IDENTITY-PLAN-001` §4.2 & §08 P10.3）。
> 当前阶段范围：**仅实现 P10.3（管理员创建注册意图、一次性凭证、Agent 本地生成密钥与 CSR、可信 HTTPS 兑换、单事务签发登记、丢失响应安全恢复及注册管理 UI）**。P10.4（TLS 1.3 mTLS 在线接入与旧 Token 迁移）、P10.5（签名期望配置下发）与 P10.6（完整 systemd 一键安装器）尚未启用。

---

## 1. 注册协议与信任引导方式

1. **首次信任锚（严禁 TOFU）**：
   - Agent 仅通过**已验证的 HTTPS** 连接 Hub 注册接口（`MinVersion: tls.VersionTLS12`，代码层禁止 `InsecureSkipVerify`、禁止跳过主机名校验、禁止忽略证书错误）。
   - 首次信任通过公开可信 HTTPS 服务端证书（系统 CA 池），或管理员带外预置的私有服务端 CA（`--ca-cert`）建立；**严禁 Trust On First Use（TOFU）直接信任首次响应返回的未知 CA**。
2. **身份权威由可信 Grant 决定**：
   - `node_uuid` 与 `trust_domain` 由 Hub 管理员创建 Grant 时在服务端生成并绑定，客户端不得自行指定或冒用其他节点 UUID。
   - `node_name` 与 `allowed_initial_capabilities` 仅作为展示与初始策略元数据，**绝不构成身份认证依据**。
   - `POST /api/enrollment/v1/bootstrap` 需在请求体携带有效一次性凭证才返回服务端分配的 `(grant_id, node_uuid, trust_domain)` 和仅用于 ClientAuth 的身份根 `client_ca_roots_pem`；也可直接向 `POST /api/enrollment/v1/redeem` 提交不含 SAN 的裸 Ed25519 CSR。

---

## 2. Grant 数据模型与状态机

持久化表位于 Hub SQLite：
- `pki_enrollment_grants`（`EnrollmentGrant`）：`grant_id`、`node_uuid`（唯一索引）、`trust_domain`、`node_name`、`enrollment_purpose`（`new_node` | `migration_reserved`）、`token_digest`（SHA-256 唯一索引，**绝不存原始凭证**）、`allowed_initial_capabilities`、`created_by`、`created_at`、`expires_at`（默认 15 分钟）、`status`、`consumed_at`、`request_id`、`csr_fingerprint`、`public_key_fingerprint`、`issued_certificate_serial`、`recovery_deadline`、`revoked_at`、`revoked_by`、`revoke_reason`。
- `pki_enrollment_challenges`（`EnrollmentRecoveryChallenge`）：`challenge_id`、`grant_id`、`request_id`、`nonce`（256-bit）、`expires_at`（60 秒）、`consumed_at`。
- `pki_enrollment_audits`（`EnrollmentAuditEvent`）：记录创建、撤销、引导、兑换、恢复及拒绝事件，**绝不记录原始凭证**。

```mermaid
stateDiagram-v2
  [*] --> pending: 管理员 CreateGrant (256-bit 凭证展示一次)
  pending --> consumed: Redeem 单事务成功 (签发 + 登记 + 消费)
  pending --> revoked: 管理员 RevokeGrant
  pending --> expired: 超过 expires_at
  consumed --> consumed: 恢复窗口内 CompleteRecovery (仅返回原证书)
```

---

## 3. 管理端与 Agent 注册 API

### 3.1 管理端接口（Owner-only + `RequirePlatformAccess` + `access.Manage` + CSRF/Origin）

- `GET /api/admin/enrollment/ui` & `GET /api/admin/enrollment/ui.js`：自研暗色管理界面（严格 CSP、`Cache-Control: no-store`）。
- `GET /api/admin/enrollment/grants`：查看所有 Grant 状态（不含 `token_digest` 与原始凭证）。
- `POST /api/admin/enrollment/grants`：创建 Grant 并**仅在本次响应中返回一次** `token`（`pierops_enroll_v1_...`）。
- `POST /api/admin/enrollment/grants/:id/revoke`：撤销尚未使用的 `pending` Grant。
- `GET /api/admin/enrollment/identities`：查看已登记 `NodeIdentity` 与 `NodeCertificate` 指纹/序列号/有效期。
- `GET /api/admin/enrollment/audits`：查看注册审计日志。

### 3.2 Agent 注册接口（仅当 PKI 已配置时启用，否则返回 `HTTP 503`）

- `POST /api/enrollment/v1/bootstrap`
- `POST /api/enrollment/v1/redeem`
- `POST /api/enrollment/v1/recover/challenge`
- `POST /api/enrollment/v1/recover/complete`

安全防护：
- Per-IP 滑动窗口限流（30 次/分钟）、并发信号量上限（16）、请求体上限 `32 KiB`（`http.MaxBytesReader`）、严格 JSON 解码（`DisallowUnknownFields`）与 10 秒上下文超时。
- 无效、过期、已撤销、已消费或恶意 CSR 一律返回统一外部错误（`enrollment credential is invalid, expired, revoked, or already consumed`），避免状态枚举。

---

## 4. 注册与丢失响应恢复时序

```mermaid
sequenceDiagram
  participant Admin as 管理员
  participant Hub as Hub (SQLite + Issuing CA)
  participant Agent as Agent 本地 (0700/0600)

  Admin->>Hub: POST /api/admin/enrollment/grants
  Hub-->>Admin: 一次性 256-bit token (仅展示一次)
  Admin-->>Agent: 带外 stdin 传入 token
  Agent->>Agent: 生成 Ed25519 私钥 node.key (0600)
  Agent->>Hub: POST /api/enrollment/v1/bootstrap {token}
  Hub-->>Agent: {grant_id, node_uuid, trust_domain}
  Agent->>Agent: 构造 CSR + 写 pending_enrollment.json (不含 token)
  Agent->>Hub: POST /api/enrollment/v1/redeem {token, request_id, csr_pem}
  Note over Hub: 单事务: 锁 Grant -> 验 CSR -> 签发 -> 写 Identity+Cert -> 消费 Grant -> 写审计
  Hub--xAgent: (若响应因网络中断丢失)
  Agent->>Hub: POST /api/enrollment/v1/recover/challenge {token, request_id, csr_pem}
  Hub-->>Agent: {challenge_id, nonce (60s)}
  Agent->>Agent: 用 node.key 签名 pierops-enroll-recover-v1\0...
  Agent->>Hub: POST /api/enrollment/v1/recover/complete {signature}
  Hub-->>Agent: 返回原已登记证书与链 (不重签/不换钥)
```

---

## 5. 原子事务边界与恢复安全约束

- **单事务不可分割**：`Service.Redeem` 通过互斥锁与单一 `db.Transaction` 调用 `pki.Service.IssueAndRegisterTx(tx, ...)`，将“校验锁定 Grant → 校验 CSR → 签发证书 → 登记 `NodeIdentity` + `NodeCertificate` → `WHERE status='pending'` 原子消费 Grant → 写入审计”绑定在同一事务内；任一步骤失败（包括数据库写入失败）即整笔回滚并丢弃内存证书，绝不出现“凭证未消费但证书已签发”或“孤立未登记证书”。
- **丢失响应恢复约束**：
  - 仅在 `consumed_at` 至 `recovery_deadline`（默认 5 分钟）内允许恢复，且同时绑定：**原 Grant 凭证摘要** + **原 `request_id`** + **原 CSR DER SHA-256 指纹** + **原节点公钥指纹** + **单次 `challenge_id`/`nonce` 的 Ed25519 私钥签名证明**。
  - 恢复仅返回**原有已登记证书**，绝不重新签发、更换公钥或创建新身份；若节点身份或证书已被撤销，恢复立即拒绝。

---

## 6. 凭证、密钥存储规范与 Agent 最小命令

- Agent 端独立实现于 `agent/internal/enrollment/client.go` 与 `agent/cmd/enroll.go`，**不跨模块导入 Hub 私有包**。
- 原始凭证仅通过 **stdin**（`--token-stdin` 或交互输入）读取，拒绝命令行参数传参，避免进入 `ps` 或 Shell 历史。
- 本地目录 `<state_dir>` 要求 `0700`，私钥、检查点和完整身份文件均为 `0600`；使用下述不可变 Generation 与单一活动指针，不再将一组平面文件依次替换。落盘前绑定 pending 身份、原 CSR/私钥及 bootstrap 固定的身份根，校验完整链。

```bash
printf '%s\n' "$PIEROPS_ENROLL_TOKEN" | ./bin/pierops-agent enroll \
  --endpoint https://hub.example.invalid \
  --state-dir /var/lib/pierops-agent/identity \
  --token-stdin
```

---

## 7. P10.3 原始阶段限制（历史，当前状态见第 8 节）

- **P10.4 mTLS 对接**：P10.4 启用在线 TLS 1.3 mTLS 监听器时，Agent 使用 `LoadIdentity` 从同一活动 Generation 读取 `node.key` + `chain.crt` 发起双向 TLS 连接，Hub 经 `pki.Service.VerifyRegisteredClientCertificate` 验证并绑定 `VerifiedIdentity.NodeUUID`；同时基于 `EnrollmentGrant.EnrollmentPurpose == migration_reserved` 的受控旧 Token 迁移流程将在 P10.4 正式设计上线。
- **当前限制**：
  1. 本阶段未开放正式 mTLS 数据上报或控制通道，既有监控/运维仍依赖原有 Token + Ed25519 操作票据；
  2. `migration_reserved` 仅作为 Grant 数据字段预留，P10.3 在 `Bootstrap`/`Redeem` 中显式拒绝未就绪的迁移兑换；
  3. 完整 Linux `systemd` 自动化安装器留待 P10.6。

## P10.3 安全收尾：注册 HTTP 边界（Codex，2026-11-28）

注册 Endpoint 必须是纯 HTTPS origin（例如 `https://hub.example.invalid`）；禁止 userinfo、query、fragment、非根路径与无效端口，默认 443 与域名大小写规范化。所有 Enrollment HTTP 重定向一律拒绝，包括同源、跨源 HTTPS、307/308 POST 重放与 HTTPS 降级；注册凭证不随重定向传递。失败只返回本地固定错误与 HTTP 状态码，不回显远端错误正文或解析异常中的响应数据，防止凭证反射与终端控制字符注入。这只是 Section 0.1 的收尾，不代表其他 Enrollment 收尾或 P10.4 已完成。

## P10.3 公网入口收尾（Codex，2026-11-28）

- 注册正文在进入 Gin/全局身份识别前限制为 32 KiB，真实连接读取 deadline 为 10 秒；正文关闭/排空也在 deadline 内完成，避免错误响应被慢客户端拖住。只接受单个完整 JSON 对象，拒绝 null、数组、未知字段和尾随数据。
- Enrollment 的一次性凭证不经过 Legacy Agent token 查询，不会被该 SQL 查询的慢日志/错误日志反射。私有站点仅对四个明确的 POST 注册/恢复入口放行，入口自身继续校验 Grant。全局日志本来即不记录 query 值；注册 handler 不记录正文或凭证。
- 默认不信任 `X-Forwarded-For`；确需反代时由 `PIEROPS_TRUSTED_PROXIES` 指定代理源 IP/CIDR（逗号分隔），不允许全网 `/0`。必须让 Hub 只接受可信代理来源连接，并由代理重建来源头；不能将公网网段加入信任列表。否则按实际 TCP 对端限流。
- 每 IP 每分钟 30 次、全局每分钟 300 次、并发 16、最多 4096 个来源桶；过期桶会清理，满容量拒绝新来源。Hub 监听器最多 512 个并发连接（含空闲连接和 WebSocket；`PIEROPS_MAX_CONNECTIONS` 可显式设置 16–65536），公网上应再配置代理连接上限、TLS/请求超时与访问日志脱敏。
- 非成功注册审计保留最近约 10000 条（按分钟清理，允许当前一分钟的有限增量）；成功的注册、签发、撤销与恢复生命周期审计不受此清理影响。过期挑战记录保留 24 小时后清理。限流拒绝发生在签发/审计事务之前，不逐条写入数据库。
- Grant 创建与撤销要求 owner、JSON 内容类型、同源 Origin/非跨站 Fetch Metadata，并执行已有敏感操作 2FA；管理页面增加验证码输入。含一次性凭证的响应显式 `Cache-Control: no-store`。
- Hub 原监听器仍是 HTTP，生产注册只允许经已验证 HTTPS 反代到回环/隔离网络；本次没有启用 mTLS。示例 Caddy 对四个注册入口免除浏览器 BasicAuth，但仍受 Grant 校验保护。PKI 未配置时接口为 503，不能靠部署示例自动生成生产 CA。

服务内部测试时钟 `Now` 只允许可信 Go 调用方设置，不属于 HTTP schema；公开兑换与恢复请求携带 `now`/`Now` 会被严格解码拒绝，凭证过期、证书有效期和恢复窗口只以 Hub 服务端时间判断。


## Agent 断点状态与本地身份 Generation（P10.3 安全收尾）

`pending_enrollment.json` 保存版本、规范化 endpoint、原 Grant ID、UUID、trust domain、request_id、原 CSR、凭证摘要和通过可信 HTTPS bootstrap 固定的 ClientAuth 根；不保存原凭证。状态依次为 `prepared`（请求未发送）、`redeem_unknown`（发送前持久化，结果可能未知）、`response_received`（完整验证后的响应已持久化）。第一次网络失败保留原状态；再次运行先用原请求兑换，若已消费再用原私钥挑战恢复。未到达 Hub 的请求因此可以继续兑换；已到达的请求不会生成新 UUID、request_id 或密钥。恢复 challenge 也必须匹配原 Grant/request_id。

已收到并持久化响应后，本地中断可离线重试落盘，无需再次调用 Hub。未知结果仍受服务端 Grant 期限与默认五分钟恢复窗口限制。超出窗口、旧格式 pending、不匹配的凭证摘要、CSR 损坏或私钥丢失，均拒绝自动重置或换钥；保留现场，由管理员核对服务端登记后决定撤销及重新授权。不能通过删除检查点来宣称恢复成功。

```text
<state_dir>/                         0700
  .identity.lock                    0600（跨进程非阻塞排他锁）
  node.key                          0600（仅注册检查点阶段）
  pending_enrollment.json            0600（仅注册检查点阶段）
  identity-layout-v1                0600（禁止指针丢失后重新注册）
  active_generation                 0600（唯一提交点）
  generations/<random-id>/          0700（不可变）
    node.key                        0600
    certificate.crt                 0600
    chain.crt                       0600
    client-ca-roots.crt              0600
    identity.json                   0600
    generation.json                 0600（文件摘要清单）
```

所有文件及目录在活动指针发布前持久化，并重读验证清单与私钥/证书匹配。使用 `os.Root` 固定目录描述符、相对读写、Unix `O_NOFOLLOW`、所有权/权限/路径检查，拒绝不可信所有者、可被他人写入的非 sticky 祖先和符号链接。系统 `/var`、`/tmp` 别名规范化后检查真实路径。并发注册立即拒绝；非 Unix 平台安全存储暂不启用。宿主 root/同 UID 攻击者控制受保护目录仍超出文件隔离保证。

存在活动指针或旧格式已注册身份时，`enroll` 一律拒绝覆盖。发布后、清理前崩溃仍以完整活动版本为准。若活动指针丢失，只有仍有完整 `response_received` 检查点时允许恢复本次未完成激活，否则拒绝重新注册并要求管理员恢复。旧完整身份不在注册命令中自动迁移。

叶证书校验以本地 pending 为依据：Grant/UUID/domain、CSR 签名及公钥、Ed25519、ClientAuth 专用 EKU、精确 DigitalSignature usage、无额外 DNS/IP/email SAN、有效期、规范序列号及 CA ID 与元数据一致，完整链必须到达 bootstrap 已固定根。Hub 票据公钥须可解析且对应 Key ID 匹配。ClientAuth 根从不加入通用 HTTPS Server CA 池，`--ca-cert` 继续只用于验证注册 HTTPS 服务端。

在线 Enrollment 要求 `PIEROPS_PKI_DIR` 的受管 Generation 模式；只配置显式三文件的静态 PKI 不开放注册（503）。公开管理端 Origin 必须是无 userinfo/path/query/fragment 的同 Host HTTPS origin；仅回环开发主机允许 HTTP。不得通过客户端自报 `X-Forwarded-Proto` 绕过。


## 8. 2026-11-29 安全收尾与 P10.4 当前实现（Codex）

注册客户端禁用所有重定向、严格 HTTPS origin，不回显恶意服务端正文；检查点区分 prepared/redeem_unknown/response_received，重试复用原请求/CSR/密钥。bootstrap 固定预期 UUID/domain/Grant 和 ClientAuth 根，完整验证返回算法、用途、时间、DER/序列号、原 Issuer、密钥及票据公钥。完整身份写入私有不可变 Generation 后单指针激活，不能覆盖已有成功身份。公网入口具有真实正文截止、大小/并发/限流桶容量与审计增长限制，显式可信代理，管理操作沿用 owner、CSRF/JSON 与二次验证。

P10.4 已开放专用 mTLS 正式传输和自动续期。受控迁移由 Identity Center owner 在服务器内部创建绑定**原 Client.UUID** 的 Grant，公开新节点注册 DTO 不能自报已有 UUID；原 `migration_reserved` 已由该受控路径实际接入，不再只是预留字段。兑换、登记、消费、待确认模式与审计同事务。首次 mTLS 确认后不可逆禁用原 Token；新节点只在确认时插入监控行，原迁移节点不重建。数据库恢复须核对独立认证 fence 和撤销账本。

原未使用 Grant 可撤销后重发；已消费的迁移 Grant 在恢复窗口结束后须先显式撤销其证书，再为原 UUID 重发，历史保留。不能覆盖已有身份目录，应保留失败现场并使用新的空目录；失败不允许换 UUID 接管另一个原节点。成功 mtls_only 后不能再用旧 Token/迁移 Grant 重置身份。自动安装与额外灾难恢复注册流程仍未实现。实际命令、Listener 分离、续期状态机和恢复表见 [MTLS.md](MTLS.md)。
