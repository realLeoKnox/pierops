# PierOps Identity PKI 架构与操作手册（P10.2）

> 对应规划基线：[PierOps Identity 开发规划书](IDENTITY-ROADMAP.md)（`PO-IDENTITY-PLAN-001` §4.1 & §08 P10.2）。
> 历史阶段范围（P10.2 原始说明）：**仅实现并交付 P10.2（PKI 基础设施、受控内部签发、身份/证书登记与离线 CA 工具）**。一次性注册凭证（P10.3）、TLS 1.3 mTLS 在线监听器与旧 Token 迁移（P10.4）、签名期望配置（P10.5）及自动化安装器（P10.6）尚未启用，不在本文宣称为已上线功能。

---

## 1. PKI 架构与信任边界

PierOps Identity 采用 **离线 Root CA + 在线受限 Issuing CA + 短期 Agent 客户端证书** 的两级 X.509 证书体系（纯 Go 标准库 `crypto/ed25519`、`crypto/x509`、`crypto/rand`、`crypto/tls` 实现，零第三方密码学依赖）：

```mermaid
flowchart TB
  subgraph Offline["离线气隙环境（管理员离线介质保管）"]
    R["PierOps Offline Root CA\nEd25519 · 10 年 · IsCA=true, MaxPathLen=1"]
  end
  subgraph OnlineHub["PierOps Hub 在线运行环境（无 Root 私钥）"]
    I["Online Issuing CA（按槽位版本化）\nEd25519 · 1 年 · IsCA=true, MaxPathLen=0"]
    S[("SQLite 身份与证书正向登记库\npki_node_identities / pki_node_certificates / pki_identity_audits")]
  end
  subgraph AgentNode["受管节点本地环境（TLS 私钥不出本机）"]
    A["Agent Client Certificate\nEd25519 · 72 小时 · ClientAuth EKU Only\nspiffe://pierops.internal/node/<uuid>"]
  end
  R -->|"pierops-pki sign-issuing（仅离线签发 CSR）"| I
  I -->|"受控内部签发 + 事务入库"| A
  I --- S
```

### 四类密钥严格隔离原则

| 密钥体系 | 持有位置 | 用途 | 隔离机制 |
| --- | --- | --- | --- |
| **Offline Root CA Key** | 管理员离线加密介质 | 仅签发/轮换 Issuing CA | **严禁进入 Hub 容器、数据库或在线主机**；`LoadIssuingAuthority` 在代码层直接拒绝加载自签名 Root CA 私钥（`ErrRootKeyForbiddenOnline`） |
| **Online Issuing CA Key** | Hub 受限目录 `<pki_dir>/issuers/<slot>/issuing.key`（`0600`） | 仅签发短期 Agent `ClientAuth` 证书 | `MaxPathLen=0` 禁止签发下级 CA；`ExtKeyUsage` 限定 `ClientAuth`；启动时强制比对禁止复用 Hub 票据签名公钥（`ErrKeyReuseForbidden`）；不在 `DownloadBackup` 备份白名单中 |
| **Hub 服务端 HTTPS TLS 证书** | 反向代理或 Hub HTTPS 监听配置 | 浏览器及 Agent 验证 Hub 服务端身份（`ServerAuth`） | 与 Agent 客户端身份 CA 信任池（`ClientCAs`）完全独立；`VerifyClientCertificateChain` 显式拒绝任何含 `ServerAuth` EKU 或 DNS/IP SAN 的证书 |
| **Hub Ed25519 票据密钥 / WireGuard 密钥** | Hub `pierops-ticket-ed25519.key` / 节点 `net-helper` `pf*.key` | 短期操作授权票据 / 数据平面加密 | 与节点连接身份认证分离；节点通过 mTLS 连接不等同于获得远程运维或 Fabric 写权限 |

### 未配置时的安全默认行为

- Hub 启动时通过 `pki.InitFromEnv` 检查环境变量。
- **未设置任何 PKI 环境变量时**：Hub **绝不静默生成新的 Root CA 或 Issuing CA**，身份 PKI 保持 `disabled`（`svc.Enabled() == false`），既有监控、终端、文件、Docker 与 Fabric 功能完全不受影响。
- **配置不完整、权限过宽（非 `0600`）、存在符号链接、密钥与证书不匹配或 CA 过期时**：Hub 启动直接 **fail-closed** 报错中止，拒绝在半初始化或降级状态下提供服务。

---

## 2. 离线 Root CA 操作指南

构建独立 PKI 管理工具 `bin/pierops-pki`：

```bash
make pki-tool
```

在**离线、无公网连接**的管理环境中初始化 Root CA（默认有效期 3650 天 / 10 年）：

```bash
./bin/pierops-pki init-root \
  --out-dir /Volumes/offline-vault/pierops-root-ca \
  --cn "PierOps Offline Root CA" \
  --days 3650
```

安全要求：
1. 生成的 `root.key` 权限强制为 `0600`（目录 `0700`），若目标文件已存在则拒绝覆盖（`ErrFileAlreadyExists`）。
2. 仅允许将公开证书 `root.crt` 复制到 Hub；`root.key` 必须离线冷备，严禁上传至 VPS、容器镜像、Git 仓库或对象存储。

---

## 3. Issuing CA 生成、签发与部署流程

日常部署与轮换采用**槽位化（Slot-based）本地生成私钥 + CSR 离线签发**流程，连 Issuing CA 的私钥也无需在跨机传输中暴露：

### 步骤 1：在 Hub 主机初始化新 Issuing CA 槽位

```bash
./bin/pierops-pki init-issuing \
  --pki-dir /etc/pierops/pki \
  --slot 2026-11-v1 \
  --cn "PierOps Issuing CA 2026-11-v1"
```

该命令创建 `/etc/pierops/pki/issuers/2026-11-v1/`（`0700`），在本地生成 `issuing.key`（`0600`）和公开请求 `issuing.csr`（`0644`），不会触碰任何已有槽位。

### 步骤 2：将 `issuing.csr` 带入离线环境由 Root CA 签发

```bash
./bin/pierops-pki sign-issuing \
  --root-cert /Volumes/offline-vault/pierops-root-ca/root.crt \
  --root-key /Volumes/offline-vault/pierops-root-ca/root.key \
  --csr ./issuing.csr \
  --out-cert ./issuing-2026-11-v1.crt \
  --days 365
```

说明：
- 默认签发 365 天（1 年），强制写入 `IsCA=true`、`MaxPathLen=0`（`MaxPathLenZero=true`）、`KeyUsageCertSign | KeyUsageCRLSign` 与 `ExtKeyUsageClientAuth`。
- 若请求有效期超过 Root CA 剩余寿命，默认直接拒绝（`ErrValidityExceedsCA`）；仅在显式传入 `--clamp-to-parent` 且剩余寿命不少于 5 分钟时安全截断至 `root.NotAfter`。

### 步骤 3：在 Hub 主机导入并原子激活槽位

```bash
./bin/pierops-pki activate-issuing \
  --pki-dir /etc/pierops/pki \
  --slot 2026-11-v1 \
  --cert ./issuing-2026-11-v1.crt \
  --root-cert ./root.crt
```

`activate-issuing` 在切换 `active_generation` 指针前会自动完成：
1. 校验 `issuing.key` 权限为 `0600`、无符号链接、且公钥与 `issuing.crt` 完全一致；
2. 合成包含 `root.crt`、当前新 Issuing CA 以及 active/overlap 且尚未过期的历史槽位 Issuing CA 的 `client-ca-bundle.crt`；
3. 调用 `LoadIssuingAuthority` 完成完整三层信任链自检；
4. 将完整信任配置写入新的不可变 Generation，逐文件及目录 fsync，再通过单一 `active_generation` 指针原子切换；进程间文件锁串行化激活、退役和撤销。

### 步骤 4：检查证书与启用 Hub PKI

```bash
# 使用 activate-issuing JSON 输出的 bundle_path（当前 Generation 内）
./bin/pierops-pki inspect --cert /etc/pierops/pki/generations/<generation>/client-ca-bundle.crt
```

Hub 可通过目录模式（推荐）或显式三文件环境变量加载：

- 目录模式：`PIEROPS_PKI_DIR=/etc/pierops/pki`（可选 `PIEROPS_PKI_TRUST_DOMAIN=pierops.internal`）
- 显式文件模式：同时设置 `PIEROPS_PKI_ISSUING_CERT`、`PIEROPS_PKI_ISSUING_KEY`、`PIEROPS_PKI_CLIENT_CA_BUNDLE`

---

## 4. 文件权限、路径边界与 TOCTOU 说明

```text
/etc/pierops/pki/                    (0700)
├── active_generation                (0600, 唯一活动 Generation 指针)
├── generation-layout-v1             (0600, 防止缺失指针时降级旧布局)
├── .generation.lock                 (0600, 跨进程激活排他锁)
├── revocation-ledger.json           (0600, 独立于 Generation 与 SQLite)
├── generations/                    (0700)
│   └── <generation>/               (0700, 不可变完整配置)
│       ├── generation.json         (0600, 版本、槽位与文件 SHA-256)
│       ├── active_slot             (0600)
│       ├── issuer-registry.json    (0600, active/overlap/retired/revoked)
│       ├── root-bundle.crt         (0600, 仅公开客户端身份根)
│       ├── client-ca-bundle.crt    (0600, 仅允许的 CA 链)
│       └── issuing.crt             (0600, 当前签发证书)
└── issuers/                         (0700)
    ├── 2026-11-v1/                  (0700, 不可变槽位)
    │   ├── issuing.key              (0600, PKCS#8 Ed25519 私钥，禁止覆盖)
    │   ├── issuing.csr              (0644)
    │   └── issuing.crt              (0644)
    └── 2027-10-v2/                  (0700, 轮换新槽位，不覆盖 v1)
        ├── issuing.key              (0600)
        ├── issuing.csr              (0644)
        └── issuing.crt              (0644)
```

所有文件写入与读取均在 `hub/internal/pki/storage.go`（及 `storage_unix.go`）中执行：
- **全祖先路径与所有权核查**：`ensureNoSymlinkChain` 从可信根目录逐级对所有祖先目录与目标文件执行 `os.Lstat` 与 UID 所有权校验（拒绝非当前用户/非 root 拥有的目录或符号链接）；
- **`O_NOFOLLOW` 防护与 TOCTOU 边界**：Unix 平台读取敏感文件通过 `syscall.Open(..., O_NOFOLLOW)` 打开并校验 `f.Stat()` 常规文件与所有权，消除叶子文件自身的 `Lstat -> Open` 竞态窗口；但需诚实说明，用户态逐级祖先 `Lstat` 仍无法在内核层面绝对消除高权限攻击者对父目录的 TOCTOU 竞争，生产环境必须配合受限宿主目录权限（`0700`）与独立服务账号隔离；
- **私钥原子写入与权限校验**：`WritePrivateKeyNew0600` 使用同目录独占临时文件 → `Chmod(0600)` → `Write` → `File.Sync()` → `Rename` → 父目录 `Sync()`，目标已存在时拒绝覆盖；读取私钥时强制校验 `mode.Perm() & 0077 == 0`，组可读或全局可读（如 `0644`）立即以 `ErrInsecureKeyPermissions` 拒绝加载。

---

## 5. 证书格式与身份约束

| 层级 | 算法 | 默认有效期 | BasicConstraints | KeyUsage | ExtKeyUsage | 身份标识 |
| --- | --- | --- | --- | --- | --- | --- |
| Root CA | `PureEd25519` | 10 年 | `IsCA=true, MaxPathLen=1` | `CertSign \| CRLSign` | `ClientAuth` | `CN=PierOps Offline Root CA` + SKI |
| Issuing CA | `PureEd25519` | 1 年（`<= Root`） | `IsCA=true, MaxPathLen=0` | `CertSign \| CRLSign` | `ClientAuth` | `CN=PierOps Issuing CA ...` + SKI/AKI |
| Agent Leaf | `PureEd25519` | 72 小时（`<= Issuing`） | `IsCA=false` | `DigitalSignature` | 仅 `ClientAuth` | 单一 URI SAN：`spiffe://<trust_domain>/node/<node_uuid>` |

关键硬性校验：
- **序列号**：128 位密码学安全随机正整数（`[2^64, 2^127-1]`），规范化为 32 位小写十六进制并在数据库建立唯一索引。
- **信任域与不可变 UUID**：默认信任域 `pierops.internal`（可通过 `PIEROPS_PKI_TRUST_DOMAIN` 配置）；节点身份绑定不可变 `node_uuid`，节点显示名变更不影响证书身份。
- **CSR 零信任审查（`ValidateNodeCSR`）**：
  - 限制大小 `<= 16 KiB`、单 PEM 块、合法 DER 与有效 Ed25519 自签名（Proof-of-Possession）；拒绝 RSA、ECDSA 等其他算法。
  - 拒绝任何携带 `BasicConstraints`（`IsCA`）、`KeyUsage`、`ExtKeyUsage`、`NameConstraints` 或未知/Critical 扩展的 CSR（`ErrForbiddenCSRExtension`）。
  - 拒绝任何携带 `DNSNames`、`IPAddresses`、`EmailAddresses` 或多 URI SAN 的 CSR（`ErrForbiddenCSRSAN`）。
  - 若 CSR 包含 `CommonName` 或 `URI SAN`，必须与服务端授权的 `(trust_domain, node_uuid)` 完全一致，防止跨节点冒用（`ErrCSRIdentityMismatch`）；签发模板完全由服务端构造，绝不直接复制 CSR 的扩展或 Subject。

---

## 6. 内部受控签发、持久化与验证接口

P10.2 代码位于 [hub/internal/pki](file:///Users/leoknox/Documents/Antigravity/Project/PierOps/hub/internal/pki) 与 [hub/cmd/pierops-pki](file:///Users/leoknox/Documents/Antigravity/Project/PierOps/hub/cmd/pierops-pki)，**不提前开放未受 Enrollment 保护的公网 HTTP 证书签发路由**。

### 数据库模型（`hub/internal/pki/store.go`）

1. `pki_node_identities`（`NodeIdentity`）：`node_uuid`（PK）、`trust_domain`、`status`（`active` / `suspended` / `revoked`）、`active_serial`、`active_pub_key_fp`、`revoked_at`、`revoke_reason`。
2. `pki_node_certificates`（`NodeCertificate`）：`serial_number`（唯一索引）、`node_uuid`、`trust_domain`、`uri_san`、`public_key_fingerprint`、`issuing_ca_id`、`issued_at`、`not_before`、`not_after`、`status`（`active` / `revoked` / `expired`）、`revoked_at`、`revoke_reason`、`audit_ref`、`actor`、`certificate_pem`（仅公开证书）。
3. `pki_identity_audits`（`IdentityAuditEvent`）：记录 `cert.issue`、`cert.issue_failed`、`cert.revoke`、`identity.revoke` 事件，**绝不写入任何私钥或秘密凭据**。

### 核心方法语义

- `Service.IssueAndRegister(ctx, req)`：
  - 拦截已撤销/挂起节点（`ErrIdentityRevoked`）及跨节点复用同一公钥（`ErrCrossNodeKeyReuse`）；
  - 在单一 SQLite 事务内写入证书登记、节点身份与审计记录；**若事务任一步骤失败，内存中的已签发证书立即丢弃返回 `nil`，杜绝出现“证书已发出但数据库未登记”的幽灵证书**。
- `Service.VerifyRegisteredClientCertificate(ctx, chainPEM, now)`：
  - 先执行完整三层 X.509 密码学验证（`Leaf -> Issuing CA -> Root CA`、`MaxPathLen=0`、纯 `ClientAuth` EKU、单一 SPIFFE URI SAN）；且**签发 CA 必须命中 `active` 或 `overlap` 槽位白名单**，客户端即便重新提交已 `retired` 或 `revoked` 的中间证书也会被 `ErrIssuerRevoked` 立即拒绝；
  - 核查独立外部撤销账本 `revocation-ledger.json` 与 SQLite `pki_revocation_watermarks` 单调水位；
  - 再执行 SQLite **正向白名单 + 完整证书身份绑定核查**：除 `SerialNumber`、`NodeUUID`、`TrustDomain`、`PublicKeyFingerprint` 外，同时校验 `IssuingCAID`、完整证书 DER SHA-256 指纹（`CertFingerprint`）、登记有效期（`NotBefore` / `NotAfter`）与证书用途（`KeyUsage` / `ExtKeyUsage`）。
- `IssuingAuthority.ServerClientTLSConfig(statusCheck)`：构造限定 TLS 1.3、`RequireAndVerifyClientCert` 的服务端 `tls.Config`（供 P10.4 mTLS 接入直接挂载）。

---

## 7. CA 轮换、备份及灾难恢复

### 7.1 日常 Issuing CA 无缝轮换（零覆盖 + 重叠验证窗口）

1. 在 Issuing CA 到期前（例如提前 30 天），运行 `pierops-pki init-issuing --slot <new-slot>` 生成新槽位密钥与 CSR；
2. 离线 Root CA 执行 `sign-issuing` 签发新 `issuing.crt`；
3. 运行 `pierops-pki activate-issuing --slot <new-slot>` 并重启/重载 Hub：
   - 新签发的 Agent 证书立即由 `<new-slot>` 签发；
   - `client-ca-bundle.crt` 自动保留尚未过期的上一代 Issuing CA 公钥证书，使所有存量 72 小时 Agent 证书在续期窗口内继续平滑通过三层链验证，**无需覆盖旧私钥，也不会造成全网瞬断**；
   - 待 72 小时存量客户端证书全部自然轮换完毕后，再按归档流程清理退役槽位。

### 7.2 备份、恢复一致性与防撤销状态回退边界

- Hub 常规备份（`/api/admin/download/backup` 的 `VACUUM INTO` 快照）包含 SQLite 中的 `pki_node_identities`、`pki_node_certificates`、`pki_identity_audits` 与 `pki_revocation_watermarks`，同时**白名单排除**任何 CA 私钥文件与外部 `revocation-ledger.json`。
- **独立撤销账本防回退机制**：
  - 每次 `RevokeCertificate`、`RevokeNodeIdentity` 或 `RevokeIssuingSlot` 会同步递增 SQLite `pki_revocation_watermarks.last_seq` 并原子写入独立的 `<pki_dir>/revocation-ledger.json`（`0600`）；
  - 当管理员将 SQLite 数据库回滚到较早时间点的备份快照（而宿主机 PKI 卷上的 `revocation-ledger.json` 保持最新）时：
    1. 快照之后签发但未入库的证书因缺失正向登记记录被 `ErrUnregisteredCertificate` 拒绝；
    2. 快照之后被撤销的证书虽在旧快照中仍显示 `active`，但因命中外部 `revocation-ledger.json` 被立即拒绝（`ErrCertificateRevoked` / `ErrIdentityRevoked`）；
    3. 其余证书在检测到 `ledger.LastSeq > dbWatermark` 时进入 **受控 fail-closed 恢复冻结**（`ErrRevocationIntegrityLost`），直到管理员调用 `ReconcileRevocationsFromLedger` 将外部撤销账本重放回数据库并同步水位；
  - 若外部 `revocation-ledger.json` 自身损坏或丢失（而 `dbWatermark > 0`），验证端同样 **fail-closed** 返回 `ErrRevocationIntegrityLost`，管理员须先在带外轮换/废止可能失陷的 Issuing CA，再执行 `ReestablishRevocationTrust` 重建一致账本基线。
- **诚实可信持久化边界**：若**整个本地环境**（包括 SQLite 与宿主机 PKI 目录上的 `revocation-ledger.json`）被同时回滚到同一旧快照且不存在任何外部可信记录，本地系统**无法自动识别快照之后发生过的历史撤销**；此类全量宿主机快照回滚场景必须通过离线 Root CA 轮换 Issuing CA 或带外重建节点信任来恢复。

### 7.3 失陷应急恢复方案

| 失陷级别 | 影响范围 | 标准处置流程 | 是否需要带外（SSH/控制台）介入 |
| --- | --- | --- | --- |
| **单节点 Agent 私钥泄露** | 该 `node_uuid` 对应的客户端身份 | 调用 `RevokeNodeIdentity` 撤销该节点身份及其全部活动证书，同时在 Fabric 中移除其 Peer 公钥 | 需带外重装/清理被攻陷节点后再重新注册 |
| **在线 Issuing CA 私钥失陷** | 攻击者可伪造短期客户端证书（但受限于 Hub 正向白名单登记；若 Hub 同时失陷则需重建 Hub） | 1. 立即隔离受损 Hub 并销毁泄露槽位私钥；<br>2. 在洁净 Hub 上用离线 Root CA 签发全新槽位 Issuing CA，**且从 `client-ca-bundle.crt` 中剔除失陷的旧 Issuing CA**（不保留重叠窗口）；<br>3. 审计 `pki_node_certificates` 中由失陷 `issuing_ca_id` 签发的记录并批量撤销 | 因剔除了失陷 Issuing CA，尚未换证的节点需通过离线 Root 信任锚重签或带外下发一次性注册令牌重新注册 |
| **离线 Root CA 私钥失陷** | 整个 PKI 信任根失效 | 1. 离线生成全新一代 Root CA 及全新 Issuing CA；<br>2. 废弃旧 `root-bundle.crt` 与旧 `client-ca-bundle.crt`；<br>3. 全量吊销旧信任根下的证书登记 | **必须通过带外信任恢复（SSH / Ansible / 宿主机控制台）**向所有受管节点重新分发新 Root CA 信任锚并重新注册 |

---

## 8. 威胁模型与当前剩余风险

| 威胁场景 | P10.2 已落地的防御机制 | 当前剩余风险 / 后续阶段边界 |
| --- | --- | --- |
| 在线 Hub 被攻陷导致 Root CA 泄露 | Root CA 私钥物理离线；在线代码拒绝加载自签名 Root CA | 攻击者仍可使用当前在线 Issuing CA 在被控期间签发短期证书，需靠离线 Root CA 废止该 Issuing CA 恢复 |
| CSR 提权（请求 `IsCA=true`、`ServerAuth`、DNS SAN 或冒充其他节点 UUID） | `ValidateNodeCSR` 白名单拒绝非 SAN 扩展、非 SPIFFE URI SAN 及跨节点身份，且签发器完全忽略 CSR 扩展独立构造证书模板 | P10.3 对接公网 Enrollment 时必须先验证一次性注册令牌与速率限制，再调用内部 `IssueAndRegister` |
| 证书签发成功但数据库落盘失败导致无审计幽灵证书 | 单事务登记失败时立即丢弃内存证书，且验证端强制要求 `pki_node_certificates` 正向白名单命中 | P10.4 接入在线 mTLS 时须统一调用 `VerifyRegisteredClientCertificate` 而非仅做纯 TLS 链校验 |
| 短期证书在 72h 窗口内被盗用 | 支持按序列号 `RevokeCertificate` 与按节点 `RevokeNodeIdentity` 即时数据库撤权 | 在线长连接断开重连前的中断控制将在 P10.4 WebSocket/RPC 会话层联动实现 |

---

## 9. 后续 P10.3 Enrollment 与 P10.4 mTLS 对接规范

1. **P10.3（一次性注册凭证 Enrollment）已落地**：详见 [Enrollment 文档](ENROLLMENT.md)。Enrollment 接口已完成 256-bit 一次性令牌摘要校验、单次消费原子锁、IP 限流与单事务 `pki.Service.IssueAndRegisterTx` 对接。
2. **P10.4（TLS 1.3 mTLS 接入）对接规范**：
   - 独立 mTLS 监听端点使用 `IssuingAuthority.ServerClientTLSConfig` 挂载 `ClientCAs`，并在握手或请求中间件层调用 `Service.VerifyRegisteredClientCertificate` 绑定经过验证的 `VerifiedIdentity.NodeUUID` 到连接上下文；
   - 旧静态 Agent Token 迁移期间必须对每个节点显式记录认证模式，防止已切换为 `mtls_required` 的节点回退使用旧静态 Token。

## Generation 迁移和恢复边界（P10.3 安全收尾）

目录模式首次解析旧布局时，在排他锁下读取、完整校验并复制旧信任配置到 Generation，再切换指针；原有槽位密钥、证书及旧平面文件不修改。后续运行只读取同一 Generation 的配置，不再读取旧平面 Registry/Bundle。私钥仍引用原不可变槽位，离线 Root 私钥不进入在线目录。

发布前失败保留旧完整版本；单一指针完成切换后，即使调用方收到后续错误，新完整版本可能已经生效，应重新解析活动指针核实，不能自动回退。首次迁移若在布局标志已持久化、指针尚未提交时中断，会拒绝启动；须核实候选目录并经受控恢复提交完整指针，不能删除标志来绕过验证。未知或损坏指针、文件摘要不符均拒绝加载。旧 Generation 暂不自动清理。

在线签发、验证和注册恢复重新选取活动完整版本；恢复从登记证书的实际 CA ID、完整 DER 指纹及签名定位原签发链，并在同一 SQLite 事务核验登记、状态与独立撤销账本。仅 active/overlap 的原 CA 可恢复，退役/撤销立即拒绝。客户端身份根只用于 ClientAuth，不能作为 Hub HTTPS ServerAuth 的自动信任源。

显式三文件加载仍是兼容的静态 PKI 配置模式，不具备目录 Generation 原子切换与独立撤销状态保证；在线 Enrollment 在该模式下明确关闭（503），须使用 `PIEROPS_PKI_DIR` 目录模式，不进行隐式 CA 导入或覆盖。目录 Generation 不防止宿主 root/同 UID 攻击者同时回滚所有配置与独立账本；需保护宿主权限和独立备份。

签发与验收均检查外部撤销账本序号与 SQLite 水位完全一致；任一方向回退或有撤销水位但账本缺失时拒绝新的签发，不能因旧证书已被拒绝就继续生成新身份。需要管理员按既有显式 reconciliation/reestablishment 流程恢复完整性。

证书的 NotBefore/NotAfter 登记值与响应元数据取自最终 DER 解析结果（X.509 秒精度），不能使用编码前带纳秒的模板时间。兼容旧记录时，仅当完整 DER 指纹及 serial 匹配、原时间恰好是 DER 时间的同秒纳秒差异，启动迁移才在单事务中归一时间并写审计；不修改证书、公钥、身份或撤销状态，其他不一致仍拒绝验证。


## 2026-11-29 P10.4 实际接入更新

上方 P10.2 的后续规划不再表示当前代码状态。P10.3 安全收尾采用完整不可变信任 Generation、真实 Issuer 恢复、独立撤销锁/账本/水位；叶证书时间元数据以编码 DER 的秒精度绑定，旧纳秒记录只在完整指纹/序列号/同秒证书精确匹配时受控规范化并审计。

P10.4 正式 Listener 位于 `internal/mtlstransport`，依赖机器服务、完整登记校验及当前 PKI Generation；不是将早期纯 TLS helper 直接挂载即视为授权。关闭会话恢复；ServerAuth 与 ClientAuth 分离。`WithVerifiedClient` 对有界派发/结果持有共享进程锁，节点/证书/CA 撤销使用排他锁；连接生命周期每秒重验、证书到期定时关闭，敏感操作即时重验。

续期按同 UUID 新 Ed25519 CSR 原子签发登记，新证书确认后最多重叠五分钟。旧序列号截止保存在数据库之外的认证 fence，随后进入独立 PKI 撤销账本；旧 SQLite 快照不能重新授权旧 Token 或延长该重叠。恢复按证书原 Issuer 取链，active/overlap 接受，retired/revoked 拒绝。在线 mTLS 与 Enrollment 必须使用 `PIEROPS_PKI_DIR` 管理模式；三文件静态模式不具备这一保证。详见 [mTLS 运维与边界](MTLS.md)。
