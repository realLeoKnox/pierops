# PierOps RC1 部署 + R1 + R6 + R8 精确操作手册（只读调研）

- 基线：`929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd`（仓库 `~/workspace/pierops-rc1-929e07d/repo`）
- 来源：`docs/MTLS.md`、`docs/ENROLLMENT.md`、`docs/PKI.md`、`docs/OPERATIONS.md`，及 hub identity/enrollment 代码（`hub/cmd/pierops-pki/main.go`、`hub/web/router/router.go`、`hub/web/install/install.go`、`hub/web/api/public/login.go`、`hub/web/api/admin/2fa.go`、`hub/web/enrollment/handler.go`、`hub/web/platform/identity.go`、`hub/internal/machine/{admin,service,fence}.go`、`hub/internal/pki/{store,revocation,transport_files}.go`、`hub/internal/mtlstransport/config.go`、`agent/cmd/{enroll,root}.go`、`agent/cmd/flags/flag.go`、`compose.yaml`、`deploy/mtls/{compose.yaml,env.example}`、`Dockerfile.hub`）。
- 本手册只写操作步骤，**未连接任何服务器、未生成任何真实密钥**。所有主机名/口令/token 均为占位符，执行时由操作者带外填入，禁止写进 Git/日志/证据文件。
- 章节映射：§1–§5 = 部署 + R1（PKI → Hub 首次安装 → owner/2FA → Grant/enroll → Agent mTLS 上线）；§6 = R6（Identity Center 冻结/恢复/撤销/证书列表）；§7 = R8（分域备份、隔离恢复、旧库与水位不一致拒绝信任）。

## 0. 全局约定与红线

| 占位符 | 含义 |
| --- | --- |
| `$HUB_HOST` | Hub 对外主机名（管理 HTTPS 与机器 mTLS 可同名不同端口；证书 SAN 必须覆盖它） |
| `$MGMT` | 管理入口 origin，如 `https://$HUB_HOST:25774`（经可信 HTTPS 反代/网关终止到 Hub 25774） |
| `$MACHINE` | 机器入口 origin，如 `https://$HUB_HOST:25775`（直连或四层 TCP passthrough，**禁止** HTTP 反代/CDN 终止 TLS） |
| `$PKI_DIR` | Hub 宿主机在线 PKI 目录（bind mount 到容器 `/app/pki`，可写） |
| `$TLS_DIR` | Hub 宿主机 ServerAuth 目录（bind mount 到容器 `/app/server-tls`，只读） |
| `$IDENTITY_DIR` | Agent 本机身份目录，如 `/var/lib/pierops-agent/identity`（0700） |

红线（代码强制，违反即 fail-closed，不要绕）：

1. 三套 CA/密钥严格分离：ClientAuth（离线 Root → 在线 Issuing → 节点叶证书）、ServerAuth（独立 CA → Hub 服务端证书）、Hub Ed25519 票据密钥。Root 私钥永不进 Hub；ServerAuth 链与 ClientAuth 链共享任一 CA 证书都会被拒（`ValidateServerAuthSeparation`）。
2. 在线 Enrollment/mTLS 只认 `PIEROPS_PKI_DIR` 受管 Generation 目录模式；显式三文件静态 PKI 模式下注册返回 503。
3. mTLS 环境变量要么全缺省（禁用），要么 `PIEROPS_MTLS_LISTEN`+`PIEROPS_MTLS_SERVER_CERT`+`PIEROPS_MTLS_SERVER_KEY` 齐全；不完整/错误拒绝启动，不静默降级。
4. Agent mTLS 模式禁止旧 Token、自动发现、`--ignore-unsafe-cert`、HTTP 明文、重定向；传输失败不回退 legacy。
5. 一次性 Grant token 只经 stdin 传给 Agent（`--token-stdin`），不进命令行参数/Shell 历史/日志；创建响应只显示一次。
6. 敏感管理操作（建 Grant、Identity manage 等）要求 owner 会话 + 同源 JSON + `X-2FA-Code` 请求头。**2FA 码必须放请求头**：这些接口请求体严格解码（`DisallowUnknownFields`），把 `2fa_code` 放进 JSON 体会被当未知字段拒绝。未绑 2FA 的账号敏感校验直接放行——所以 §4 必须先绑 2FA 再做 R1/R6，否则等于没有二次验证。

构建产物（在可信构建机，同一检出）：

```sh
make pki-tool   # -> bin/pierops-pki（Hub 镜像内没有这个工具，只有 pierops-hub 与 pierops-config）
make agent      # -> bin/pierops-agent（或 make agent-linux 取验收包并校验 SHA256SUMS）
```

容器运行用户为系统用户 `pierops`（`Dockerfile.hub`，UID 由镜像分配，执行前在镜像内 `id pierops` 核实）。下文所有 bind mount 目录须属主为该 UID（或 root）、目录 0700、私钥 0600；不要用 `chmod 777` 修挂载权限。

## 1. ClientAuth PKI：离线 Root → Issuing 槽位 → 激活

`pierops-pki` 全部子命令：`init-root`、`init-issuing`、`sign-issuing`、`activate-issuing`、`retire-issuing`、`revoke-issuing`、`inspect`、`verify-chain`。它**不支持**生成 ServerAuth CA/服务端证书（见 §2 用 openssl）。

### 1.1 离线 Root CA 初始化（离线/气隙环境执行）

```sh
install -d -m 700 /Volumes/offline-vault/pierops-root-ca
./bin/pierops-pki init-root \
  --out-dir /Volumes/offline-vault/pierops-root-ca \
  --cn "PierOps Offline Root CA" \
  --days 3650
```

- 参数：`--out-dir` 必填；`--cn` 默认 `PierOps Offline Root CA`；`--days` 默认 3650，范围 1–7300。
- 产物：`root.key`（0600，Ed25519，目标已存在则拒绝覆盖）、`root.crt`（公开证书）。stdout 输出 JSON：`status/ca_id/serial_number/key_path/cert_path/not_before/not_after/warning`，记录 `ca_id` 与序列号入证据。
- 只有 `root.crt` 可以离开离线环境；`root.key` 冷备，严禁上传 VPS/容器/Git/对象存储。

### 1.2 Hub 主机初始化 Issuing 槽位（私钥本地生成，不跨机传输）

```sh
install -d -m 700 "$PKI_DIR"        # 属主改为容器 pierops UID
./bin/pierops-pki init-issuing \
  --pki-dir "$PKI_DIR" \
  --slot 2026-12-v1 \
  --cn "PierOps Issuing CA 2026-12-v1"
```

- 参数：`--pki-dir`、`--slot` 必填（槽位名不可变、不可覆盖已有槽位，如 `2026-12-v1`）；`--cn` 默认 `PierOps Issuing CA`。
- 产物：`$PKI_DIR/issuers/2026-12-v1/`（0700）下 `issuing.key`（0600）、`issuing.csr`（0644）。stdout JSON：`status/slot/key_path/csr_path`。
- 只把 `issuing.csr` 带入离线环境。

### 1.3 离线 Root 签发 Issuing 证书

```sh
./bin/pierops-pki sign-issuing \
  --root-cert /Volumes/offline-vault/pierops-root-ca/root.crt \
  --root-key  /Volumes/offline-vault/pierops-root-ca/root.key \
  --csr ./issuing.csr \
  --out-cert ./issuing-2026-12-v1.crt \
  --days 365
```

- 参数：`--root-cert/--root-key/--csr/--out-cert` 必填；`--cn` 可选覆盖；`--days` 默认 365，范围 1–3650；`--clamp-to-parent` 仅当请求有效期超过 Root 剩余寿命时显式截断（默认直接拒绝）。
- 前置检查：`root.key` 必须是常规非符号链接文件且权限无组/其他位（0600），否则报错。
- 强制写入：`IsCA=true`、`MaxPathLen=0`、`KeyUsage=CertSign|CRLSign`、`ExtKeyUsage=ClientAuth`。stdout JSON 含 `ca_id/serial_number/not_before/not_after`。

### 1.4 回 Hub 主机导入并原子激活

```sh
./bin/pierops-pki activate-issuing \
  --pki-dir "$PKI_DIR" \
  --slot 2026-12-v1 \
  --cert ./issuing-2026-12-v1.crt \
  --root-cert ./root.crt
```

- 四个参数均必填。激活前自动校验：`issuing.key` 0600/无符号链接/公钥与证书一致、合成 `client-ca-bundle.crt`（Root + 新 Issuing + 未过期的 active/overlap 历史槽位）、完整三层链自检；然后写不可变 Generation 并原子切换 `active_generation` 指针（进程锁串行化）。
- stdout JSON：`generation/status/active_slot/ca_id/serial_number/cert_path/bundle_path/not_before/not_after`。记录 `generation` 与 `bundle_path`。
- 校验：`./bin/pierops-pki inspect --cert <bundle_path>`（输出每张证书 subject/issuer/serial/ca_id/is_ca/max_path_len/签名算法/URI SAN/有效期）。
- 激活后 `$PKI_DIR` 布局（全部 0700/0600）：`active_generation`、`generation-layout-v1`、`.generation.lock`、`revocation-ledger.json`（独立撤销账本，首次撤销时生成）、`generations/<gen>/{generation.json,active_slot,issuer-registry.json,root-bundle.crt,client-ca-bundle.crt,issuing.crt}`、`issuers/<slot>/{issuing.key,issuing.csr,issuing.crt}`。
- 轮换/退役/撤销（R6 应急时用）：新槽位重复 1.2–1.4（旧槽位自动 overlap，存量 72h 叶证书平滑续期）；`retire-issuing --pki-dir "$PKI_DIR" --slot <旧槽位> --reason normal_rotation_complete`；失陷时 `revoke-issuing --pki-dir "$PKI_DIR" --slot <槽位> --reason ca_compromised`（同时写独立撤销账本）。激活/退役/撤销后需重启或重载 Hub 才对新签发完全生效，按发布窗口安排。

## 2. ServerAuth CA 与 Hub 服务端证书（工具不支持，用 openssl）

代码硬性要求（`ValidateServerAuthSeparation` + `ReadServerKeyPair`）：叶证书非 CA、无 `CertSign`、**ExtKeyUsage 恰好只有 `serverAuth`**、能用独立 Server CA 根验证通过、链中任一证书不得与 ClientAuth Root/Issuing 相同；私钥文件 0600、非符号链接；Agent 侧按主机名/IP SAN 验证。以下用独立 ECDSA P-256 CA（与 ClientAuth 完全无关的一把钥匙）：

```sh
install -d -m 700 "$TLS_DIR"   # 属主改为容器 pierops UID；CA 私钥建议另存离线/受限目录，不要长期放 $TLS_DIR

# 2.1 独立 ServerAuth 根 CA（离线或受限环境生成，只把根证书分发给 Hub 与 Agent）
openssl ecparam -genkey -name prime256v1 -noout -out server-ca.key
chmod 600 server-ca.key
openssl req -new -x509 -key server-ca.key -out server-ca.crt -days 3650 \
  -subj "/CN=PierOps ServerAuth CA" \
  -addext "basicConstraints=critical,CA:true,pathlen:0" \
  -addext "keyUsage=critical,keyCertSign,cRLSign"

# 2.2 Hub 服务端叶证书（SAN 必须覆盖 $HUB_HOST；IP 接入则加 IP SAN）
openssl ecparam -genkey -name prime256v1 -noout -out "$TLS_DIR/server.key"
chmod 600 "$TLS_DIR/server.key"
openssl req -new -key "$TLS_DIR/server.key" -out server.csr -subj "/CN=$HUB_HOST"
openssl x509 -req -in server.csr -CA server-ca.crt -CAkey server-ca.key \
  -CAcreateserial -out server.crt -days 365 \
  -extfile <(printf '%s\n' \
    "subjectAltName=DNS:$HUB_HOST" \
    "basicConstraints=critical,CA:false" \
    "keyUsage=critical,digitalSignature" \
    "extendedKeyUsage=serverAuth")

# 2.3 组装 overlay 期望的三个文件
cat server.crt server-ca.crt > "$TLS_DIR/server-chain.crt"   # 叶 + 中间/根
cp server-ca.crt "$TLS_DIR/server-ca.crt"                    # 独立根（Hub 自检 + 分发给 Agent）
chmod 644 "$TLS_DIR/server-chain.crt" "$TLS_DIR/server-ca.crt"
```

- 若 `$HUB_HOST` 是 IP：SAN 改 `IP:<地址>`；DNS+IP 双接入写 `subjectAltName=DNS:...,IP:...`。
- 管理入口 HTTPS（§4/§5 的 enroll 与 admin API）是另一条 TLS：可由可信反代/网关终止（仓库 `deploy/gateway/` 为 Caddy `tls internal` 验收网关，自带第三套本地 CA，Agent 需信任其根或 enroll 时 `--ca-cert` 指向它）。若管理入口也用上面这套 ServerAuth CA 签发（SAN 覆盖管理域名），enroll 的 `--ca-cert` 与运行的 `--server-ca-cert` 可指向同一 `server-ca.crt`；否则两者是不同文件，不要混。
- 公开可信证书（系统根）也可作 ServerAuth：此时 `PIEROPS_MTLS_SERVER_CA` 可不设、Agent 不带 `--server-ca-cert`；但 overlay 文件默认指向 `/app/server-tls/server-ca.crt`，用系统根时要改 overlay 环境，不要留一个对不上的根文件。

## 3. Hub 部署（Compose + mTLS overlay）

```sh
cp deploy/mtls/env.example deploy/mtls/.env   # 已被 Git 忽略；只填路径/地址/信任域，不写任何凭证
# 编辑 deploy/mtls/.env：
#   PIEROPS_PKI_HOST_DIR=$PKI_DIR
#   PIEROPS_SERVER_TLS_HOST_DIR=$TLS_DIR
#   PIEROPS_PKI_TRUST_DOMAIN=pierops.internal
#   PIEROPS_MTLS_BIND_HOST=<明确选择的可达地址；默认 127.0.0.1 仅本机>
#   PIEROPS_MTLS_PORT=25775
docker compose --env-file deploy/mtls/.env -f compose.yaml -f deploy/mtls/compose.yaml config   # 先审渲染结果
docker compose --env-file deploy/mtls/.env -f compose.yaml -f deploy/mtls/compose.yaml up -d --build
```

overlay 注入的环境（容器内）：`PIEROPS_PKI_DIR=/app/pki`（bind 可写）、`PIEROPS_PKI_TRUST_DOMAIN`、`PIEROPS_IDENTITY_STATE_DIR=/app/data/pierops-identity`（认证 fence 在数据卷内）、`PIEROPS_MTLS_LISTEN=0.0.0.0:25775`、`PIEROPS_MTLS_SERVER_CERT=/app/server-tls/server-chain.crt`、`PIEROPS_MTLS_SERVER_KEY=/app/server-tls/server.key`、`PIEROPS_MTLS_SERVER_CA=/app/server-tls/server-ca.crt`（`$TLS_DIR` 只读挂载）。管理端口默认 `127.0.0.1:25774`（`PIEROPS_BIND_HOST/PIEROPS_PORT` 可调），数据卷 `pierops-data:/app/data`。

启动自检（日志）：票据密钥 `generated/loaded Ed25519 ticket signing key (id=...)`、`loaded Issuing CA (ca_id=... trust_domain=...)`；若出现 `PierOps Identity PKI is disabled` 说明 PKI 环境没生效，先停下排查，不要继续建 Grant。两个 Listener 启动时同时绑定，机器端口绑定失败不会留下半启动服务。健康检查：`GET /ping` 返回 `pong`。

注意顺序：Bootstrap 在首次安装向导之前就初始化 PKI/fence/mTLS 配置，所以 §1/§2 必须在第一次 `up` 之前备好；配置错误会直接启动失败（fail-closed），修好再起，不要先裸起再补 PKI 后假装同一实例。

## 4. Hub 首次安装（创建 owner）、登录、2FA/TOTP 绑定

以下 curl 均在操作者机器执行，`$MGMT` 为管理 HTTPS origin；本地回环验收时可用 `http://127.0.0.1:25774`（仅 loopback 例外，enrollment/identity 管理接口的 Origin 检查只放行 https 或 loopback http）。

### 4.1 首次安装 API（仅当用户表为空时向导激活，否则 404）

```sh
curl -sS "$MGMT/api/install/status"
# 期望：{"status":"success","message":"","data":{"state":"ready","required":true}}

curl -sS -X POST "$MGMT/api/install/complete" \
  -H 'Content-Type: application/json' \
  --data '{
    "username": "<owner用户名>",
    "password": "<8-256字符，含大写+小写+数字>",
    "sitename": "PierOps",
    "description": "",
    "metric_dsn": "./data/metrics.db"
  }'
# 期望：{"status":"success","message":"installation completed","data":{}}
```

- 字段：`username` 1–64 字符；`password` 8–256 字符且含大/小写字母与数字；`sitename` 1–100 字符必填；`description` ≤1000；`metric_dsn` 必填且须能推断驱动（`./data/metrics.db` → SQLite 默认路径；也可填 MySQL/PostgreSQL DSN，提交时会真实测试连接 15 秒）。未知字段拒绝。
- 创建的账号 `access_role` 默认 `owner`。完成后向导自动关闭、正常服务在同一进程继续启动；再次调用 complete 返回 409/404 属正常。
- 口令只经上述请求体传递，不要写进脚本文件/证据；执行后清 Shell 历史中的该行。

### 4.2 登录 API（拿会话 cookie）

```sh
curl -sS -c cookies.txt -X POST "$MGMT/api/login" \
  -H 'Content-Type: application/json' \
  --data '{"username":"<owner用户名>","password":"<口令>"}'
# 绑了 2FA 后必须加："2fa_code":"<6位TOTP>"
# 期望：{"status":"success","message":"","data":{"set-cookie":{"session_token":"..."}}}
# 同时 Set-Cookie: session_token（HttpOnly，SameSite=Lax，30 天；https 下带 Secure）
```

- 必须是 `application/json`，否则 415；限流：IP/账号/全局令牌桶，429 带 `Retry-After: 10`，不要脚本狂重试。
- 后续 admin 请求统一带 `-b cookies.txt`，并带同源头：`-H "Origin: $MGMT" -H 'X-Requested-With: PierOps'`。

### 4.3 2FA/TOTP 绑定 API（浏览器会话专用，API Key 不可用）

```sh
# 状态
curl -sS -b cookies.txt "$MGMT/api/admin/2fa/status"
# 期望 data: {"enabled":false,"username":"..."}

# 生成待绑定二维码（须回送当前口令；5 分钟有效；响应是 PNG，绑定 ID 在响应头）
curl -sS -b cookies.txt -D - -o totp-qr.png -X POST "$MGMT/api/admin/2fa/generate" \
  -H 'Content-Type: application/json' -H "Origin: $MGMT" -H 'X-Requested-With: PierOps' \
  --data '{"password":"<当前口令>"}'
# 记下响应头 X-Binding-ID；用验证器 App 扫 totp-qr.png（图片含 TOTP secret，扫完即删，不要入证据）

# 启用（绑定 ID + 当前 6 位码都走请求头；同一会话；错 5 次或过期作废，须重新 generate）
curl -sS -b cookies.txt -X POST "$MGMT/api/admin/2fa/enable" \
  -H "Origin: $MGMT" -H 'X-Requested-With: PierOps' \
  -H 'X-Binding-ID: <上一步响应头>' -H 'X-2FA-Code: <6位TOTP>'
# 期望：{"status":"success","message":"","data":"2FA enabled successfully"}

# 取消待绑定（可选）：POST /api/admin/2fa/cancel，带 X-Binding-ID，返回 204
# 解绑（慎用）：POST /api/admin/2fa/disable，带 X-2FA-Code 当前码
```

绑定后重新登录验证一次（4.2 带 `2fa_code`），再进入 §5。注意 TOTP 码在敏感操作里是逐请求校验、同一时间窗内可重复使用（无全局单次消费），证据里只记「已验证」不记码值。

## 5. R1：Grant 创建 → Agent enroll → mTLS 运行上线

### 5.1 创建新节点 Grant（owner + 2FA 头）

```sh
curl -sS -b cookies.txt -X POST "$MGMT/api/admin/enrollment/grants" \
  -H 'Content-Type: application/json' -H "Origin: $MGMT" -H 'X-Requested-With: PierOps' \
  -H 'X-2FA-Code: <6位TOTP>' \
  --data '{
    "node_name": "<节点显示名，1-64字符>",
    "enrollment_purpose": "new_node",
    "allowed_initial_capabilities": [],
    "ttl_minutes": 15
  }'
```

- 字段：`node_name` 必填；`enrollment_purpose` 省略默认 `new_node`（公开接口不要传 `migration_reserved`，迁移 Grant 只能由 §6 Identity Center 内部绑定原 UUID 创建）；`allowed_initial_capabilities` 仅元数据、不构成授权；`ttl_minutes` 省略默认 15，范围 1–1440（1 分钟–24 小时）。
- 期望响应 `data.grant` 含 `grant_id`（`grant-...`）、服务端分配的 `node_uuid`、`trust_domain`、`expires_at`、`status:"pending"`；`data.token`（`pierops_enroll_v1_...`，256-bit）**只出现这一次**，立即带外交付 Agent 机，不要落盘/入证据。PKI 未启用时返回 503。
- 辅助查询：`GET /api/admin/enrollment/grants`（`data.pki_enabled` + Grant 列表，不含 token/摘要）、`GET /api/admin/enrollment/identities`（身份+证书登记）、`GET /api/admin/enrollment/audits`。撤销未用 Grant：`POST /api/admin/enrollment/grants/<grant_id>/revoke`，体 `{"reason":"..."}`，同样带 2FA 头；仅 `pending` 可撤销。

### 5.2 Agent enroll（管理 HTTPS，一次性兑换）

Agent 机预备：身份目录空目录 0700、属主为 Agent 运行用户；管理入口 CA 根证书文件（如网关本地 CA 根，或 §2 的 `server-ca.crt`，取决于管理入口用哪套证书）。

```sh
install -d -m 700 "$IDENTITY_DIR"
printf '%s\n' "$ENROLL_TOKEN" | ./pierops-agent enroll \
  --endpoint "$MGMT" \
  --state-dir "$IDENTITY_DIR" \
  --ca-cert /etc/pierops/mgmt-ca.crt \
  --token-stdin
unset ENROLL_TOKEN
```

- 参数：`--endpoint` 必填且必须是纯 HTTPS origin（无 userinfo/query/fragment/非根路径）；`--state-dir` 默认 `/var/lib/pierops-agent/identity`；`--ca-cert` 可选（私有管理 CA 时必填，系统可信证书则省略）；`--token-stdin` 从 stdin 读一行 token（不加此标志会交互提示，同样从 stdin 读）。
- 内部流程（无需手工调 API）：本地生成 Ed25519 私钥 → `POST /api/enrollment/v1/bootstrap {token}` 固定 `grant_id/node_uuid/trust_domain` 与 ClientAuth 根 → 写检查点 → `POST /api/enrollment/v1/redeem {token,request_id,csr_pem}` 单事务签发登记消费 → 完整验证后写不可变 Generation 并原子切换 `active_generation`。响应丢失时同目录原样重跑本命令，走 `recover/challenge`+`recover/complete` 私钥签名恢复原证书（默认 5 分钟窗口），不要删检查点、不要换目录重领。
- 期望 stdout JSON：`{"status":"enrolled","node_uuid":...,"trust_domain":...,"serial_number":...,"not_after":...,"state_dir":...}`。核对 `node_uuid` 与 5.1 的 `data.grant.node_uuid` 一致，记录 `serial_number`。
- 已有活动身份的目录再次 enroll 一律拒绝覆盖；失败现场保留审查，新注册用新的空目录（且须 owner 先撤销已签发证书再重发 Grant，见 §6）。

### 5.3 Agent 以 mTLS 模式运行（机器端口）

命令行方式（本地运维能力默认全关，先以纯监控上线）：

```sh
./pierops-agent \
  --auth-mode mtls \
  --endpoint "$MACHINE" \
  --identity-dir "$IDENTITY_DIR" \
  --server-ca-cert /etc/pierops/server-ca.crt \
  --disable-auto-update
```

或配置文件方式 `/etc/pierops/agent.json`（0600，属主 Agent 用户），以 `--config /etc/pierops/agent.json` 启动：

```json
{
  "auth_mode": "mtls",
  "endpoint": "https://<HUB_HOST>:25775",
  "identity_dir": "/var/lib/pierops-agent/identity",
  "server_ca_cert": "/etc/pierops/server-ca.crt",
  "disable_auto_update": true,
  "interval": 3
}
```

- 参数/字段对照：`--auth-mode`/`auth_mode`（`legacy`|`mtls`，默认 legacy，无自动回退）、`--endpoint`/`endpoint`（mTLS 时必须是机器 HTTPS origin）、`--identity-dir`/`identity_dir`、`--server-ca-cert`/`server_ca_cert`（私有 ServerAuth 根；系统根则省略）、`--disable-auto-update`/`disable_auto_update`（默认已是 true，但配置文件里写了 false 会直接启动报错，PierOps 禁止上游自动更新）。
- **优先级坑**：启动顺序是命令行 flag → 环境变量（`AGENT_AUTH_MODE`、`AGENT_ENDPOINT`、`AGENT_IDENTITY_DIR`、`AGENT_SERVER_CA_CERT` 等）覆盖 → `--config` 文件再覆盖前两者。验收时只用一种来源，并检查 systemd unit/环境里没有残留 `AGENT_TOKEN`、`AGENT_AUTO_DISCOVERY_KEY`、`AGENT_IGNORE_UNSAFE_CERT`。未知 flag 被静默忽略（拼写错误不会报错），逐字核对参数名。
- mTLS 模式下 UUID 与 Hub 票据公钥从已验证身份 Generation 读取；显式 `--node-uuid/--hub-public-key` 与身份冲突会拒绝。开启任何本地运维能力（`--enable-file-read/write`、`--enable-terminal`、`--enable-exec`、`--enable-docker-read/write`、`--enable-network-*`）时两者必填，且文件根不得与身份目录交叠、终端/执行须配非 root `--execution-user`；R1 纯监控阶段保持全关。
- 首次连接即完成身份确认：新节点在确认事务时创建监控行、模式落 `mtls_only`。验收判据：Agent 日志无认证错误且持续上报；Hub 侧 §6 列表中该节点 `auth_mode:"mtls_only"`、`integrity_ok:true`、`connections` 含机器连接、`current_serial` 与 enroll 输出一致。节点叶证书默认 72 小时，Agent 在生命周期 45%–55% 自动续期换钥（旧序列号重叠截止最多 5 分钟），无需人工干预；长时间离线致证书过期且无有效候选时拒绝运行、不能用旧 Token 续期，按 §6 故障表处理。

## 6. R6：Identity Center API（列表/冻结/恢复/撤销）

入口页面 `/api/admin/identity/ui`；以下 API 均需 owner 会话，写操作另需同源 JSON + `X-2FA-Code` 头。统一响应壳 `{"status":"success","message":"","data":...}`；写操作被拒统一 409 `identity operation rejected; refresh state and audit before retrying`（不泄露细节，先刷新状态与审计再决定是否重试）。PKI/machine 服务未启用时 503。

### 6.1 节点与证书列表

```sh
curl -sS -b cookies.txt "$MGMT/api/admin/identity/nodes?page=0"
curl -sS -b cookies.txt "$MGMT/api/admin/identity/nodes/<node_uuid>/audits"
```

- `nodes` 每页 100 条（`page` 0–100000），每项：`node_uuid/name/auth_mode/integrity_ok/connections/current_serial/last_renewed_at/certificates[]/migration`。`auth_mode` ∈ `legacy|migration_pending|mtls_only|suspended|revoked`；DB 与外部 fence 不一致时 `auth_mode:"integrity_error"`、`integrity_ok:false`（R8 判据之一）。
- `certificates` 为最近 10 张：`serial/status/fingerprint`（完整 DER 指纹）`/issuing_ca_id/issued_at/not_before/not_after/remaining_seconds`；状态可能被实时修正为 `expired`/`unavailable`。响应永不含 Token、凭证摘要、私钥或 PEM。
- `audits` 返回 `machine/pki/enrollment` 三类审计各最近 100 条。

### 6.2 写操作统一入口

```sh
curl -sS -b cookies.txt -X POST "$MGMT/api/admin/identity/nodes/<node_uuid>/manage" \
  -H 'Content-Type: application/json' -H "Origin: $MGMT" -H 'X-Requested-With: PierOps' \
  -H 'X-2FA-Code: <6位TOTP>' \
  --data '{"action":"<见下表>","confirm_uuid":"<完整node_uuid>","reason":"<必填，≤255字符>"}'
```

`confirm_uuid` 必须与路径 UUID 逐字一致，`reason` 必填；未知字段拒绝。动作表：

| action | 额外字段 | 前置条件与效果 |
| --- | --- | --- |
| `migration` | — | 为原 legacy 节点创建绑定原 UUID 的一次性迁移 Grant，响应 `data` 含 `grant`+`token`（只显示一次）；模式转 `migration_pending`。之后按 5.2 在**新空身份目录** enroll、按 5.3 切 mTLS；首次确认后旧 Token 不可逆失效、旧连接关闭 |
| `revoke-grant` | `grant_id` | 仅撤销该节点 `pending` 的迁移 Grant；之后可重新 `migration` |
| `freeze` | — | 仅 `mtls_only` 可冻结 → `suspended`；主动断开连接、清队列/终端/文件流；fence 先落盘 |
| `resume` | — | 仅 `suspended` 且已确认过、当前登记证书仍有效未撤销未过重叠截止时恢复 → `mtls_only`；不恢复 Token |
| `revoke-cert` | `serial` | 撤销该节点名下指定序列号证书（写 DB 水位 + 独立撤销账本），断开该序列号连接；节点身份本身不撤销 |
| `revoke-node` | — | 永久撤销：先写 fence `revoked`，再撤销 PKI 身份及全部证书；legacy 无 PKI 登记的节点只落 fence。**不可恢复**，新身份须新注册+新授权；不联动 WireGuard Peer（数据平面另行处理） |
| `reconcile` | — | 仅把外部 fence 的限制模式同步回 DB（旧库恢复后用，见 §7.4）；fence 无此节点则拒绝；不能把模式改宽松 |

R6 验收顺序建议（测试节点）：列表核对 → `freeze` 后确认 Agent 断连且重连被拒、legacy Token 亦被拒 → `resume` 后 Agent 以原证书重连成功 → `revoke-cert` 当前序列号后连接被断且该证书再认证被拒（注意自动续期可能已换新序列号，先列表确认 `current_serial`）→ 另一测试节点 `revoke-node` 后 freeze/resume/migration 均被拒。每步后查 `audits` 留痕。

## 7. R8：分域备份、隔离恢复、旧库与水位不一致拒绝信任

### 7.1 备份分域（缺一域即不完整）

| 域 | 内容 | 位置 | 说明 |
| --- | --- | --- | --- |
| A. Hub 数据卷 | `komari.db`（主库，含身份/证书登记、Grant、撤销水位 `pki_revocation_watermarks`、模式表）、`metrics.db`、`pierops-ticket-ed25519.key`（0600）、`pierops-identity/`（认证 fence：`auth-fence.json`+`layout-v1`+运行锁）、`terminal-recordings/`、theme/plugin 等 | 卷 `pierops-data` → 容器 `/app/data` | fence 默认就在数据卷内（overlay 设 `PIEROPS_IDENTITY_STATE_DIR=/app/data/pierops-identity`）；整卷备份会把 DB 与 fence 绑在同一时间点 |
| B. 在线 PKI 目录 | `active_generation`、`generations/**`、`issuers/*/issuing.key`（0600）、`revocation-ledger.json`（独立撤销账本）、`issuer-registry` 等 | 宿主机 `$PKI_DIR`（bind mount，不在数据卷内） | 账本与水位是防回滚核心，必须能与 A 分开恢复/保留 |
| C. ServerAuth | `server-chain.crt`、`server.key`（0600）、`server-ca.crt` | 宿主机 `$TLS_DIR`（只读挂载） | CA 私钥若另存离线，单独登记保管 |
| D. 离线 Root | `root.key`（0600）+ `root.crt` | 离线介质 | 永不进 Hub 备份包 |
| E. Agent 身份 | `$IDENTITY_DIR` 全部（Generation 含节点私钥） | 各 Agent 机 | 按私钥材料加密备份、按证书生命周期销毁；过期备份不能复活身份 |

**重要落差**：Hub 内置 `GET /api/admin/download/backup` 的 zip 白名单只有 `favicon.ico/font.ttf/theme//plugin//metrics.db` + `VACUUM INTO` 的 `komari.db`，**不含**票据私钥、fence、终端录制、PKI 目录与撤销账本。它只能当主库一致性快照，不能当 R8 完整备份。R8 必须做卷/目录级分域备份：

```sh
# A 域：短暂停服后整卷打包（保证 SQLite 一致性）；或在线时先用 download/backup 取 komari.db 快照再单独拷其余文件
docker compose --env-file deploy/mtls/.env -f compose.yaml -f deploy/mtls/compose.yaml stop hub
docker run --rm -v pierops_pierops-data:/data:ro -v "$(pwd)/backups:/out" alpine:3.21 \
  tar -czf "/out/pierops-data-$(date -u +%Y%m%dT%H%M%SZ).tar.gz" -C /data .
# B/C 域：停服期间同步打包（保留权限与属主信息，加密存放）
tar -czpf "backups/pierops-pki-$(date -u +%Y%m%dT%H%M%SZ).tar.gz" -C "$(dirname "$PKI_DIR")" "$(basename "$PKI_DIR")"
tar -czpf "backups/pierops-server-tls-$(date -u +%Y%m%dT%H%M%SZ).tar.gz" -C "$(dirname "$TLS_DIR")" "$(basename "$TLS_DIR")"
docker compose --env-file deploy/mtls/.env -f compose.yaml -f deploy/mtls/compose.yaml start hub
```

每份备份登记：时间、Hub 镜像/提交、A/B/C 各自 SHA-256、当时撤销账本 `last_seq` 与 fence `sequence`（见 7.4 只读核对命令）。备份包含私钥（票据/Issuing/Server），必须加密存储，禁止明文外泄/入 Git。

### 7.2 隔离恢复（先隔离验证，再谈替换正式环境）

1. 独立 Compose 项目名、独立数据卷、独立 `$PKI_DIR`/`$TLS_DIR` 副本目录、不同宿主机端口、管理与机器端口只绑 `127.0.0.1`；`PIEROPS_FABRIC_PAUSED=true` 防恢复实例对外发 Fabric 动作。绝不与正式 Hub 共享同一 fence/PKI 目录（运行锁会拒绝第二个 Hub，同状态双开本身就是事故）。
2. 解包 A 到新卷、B/C 到新目录，逐项核权限：目录 0700、私钥/账本/fence 文件 0600、属主为容器 `pierops` UID。
3. 用隔离 `.env`（指向副本目录与隔离端口）先 `config` 审渲染，再 `up -d`。启动日志核对票据 `key_id`、Issuing `ca_id` 与备份登记一致。
4. 功能核对：owner 登录（+2FA）、`GET /api/admin/identity/nodes` 中各节点 `integrity_ok:true`、模式与备份时一致；用一台测试 Agent（身份目录副本或新 enroll）连隔离机器端口确认上报；审计/历史可读。
5. 隔离验证通过后才允许按变更流程替换正式数据卷/目录；替换前再对正式环境做一次 7.1 备份留回退点。

### 7.3 旧库恢复的正确姿势

- **同点恢复**（A+B+C 同一时间点）：受支持的完整恢复，按 7.2 走。
- **只回滚 DB、保留当前 B 域账本与 fence**：这是防降级设计要拦截的场景——恢复出的旧库会被拒绝信任（7.4），不是故障。不要为了「让它能用」去一起回滚账本/fence、删 `layout-v1`/`generation-layout-v1` marker、手改水位或模式表；这些都属于绕过，验收应判失败。
- 全部状态（DB+账本+fence+PKI）被同一宿主 root 协调回滚到同一旧快照时，本地机制无法自证发生过撤销——这是已声明的边界，靠离线 Root 轮换 Issuing/带外重建信任恢复，不在 R8 自动化判据内。

### 7.4 水位/fence 不一致的验证方法（R8 核心判据）

前置构造：在隔离环境先完成一次撤销动作（如 §6 `revoke-cert` 或 `freeze`），使账本/fence 前进；再只把 `komari.db` 换回撤销之前的旧快照（A 域其余文件、B 域账本、fence 保持当前），重启隔离 Hub。然后逐项验证「拒绝信任」：

```sh
# 只读核对三处序号（在隔离副本上执行，不改任何文件）
sqlite3 "file:komari.db?mode=ro" "SELECT last_seq FROM pki_revocation_watermarks WHERE id=1;"
jq '.last_seq' "$PKI_DIR/revocation-ledger.json"
jq '{sequence, nodes}' pierops-identity/auth-fence.json
sqlite3 "file:komari.db?mode=ro" "SELECT node_uuid, mode, fence_sequence FROM pki_node_auth_modes;"
```

期望与判据：

1. 序号不一致可见：旧库 `last_seq` < 账本 `last_seq`（或账本缺失而 DB 水位 >0）；fence 中节点 `mode/sequence` 与旧库模式表不一致。
2. 机器认证被拒：该节点 Agent 以 mTLS 重连失败（Hub 侧 `ErrRevocationIntegrityLost`/完整性拒绝）；快照后被撤销的证书即使旧库里显示 active 也被账本命中拒绝；快照后新签发的证书因旧库无正向登记被拒。
3. Legacy 不复活：已确认 mTLS 的节点用旧 Token 连接被拒（fence 限制模式优先）。
4. 新签发被拒：在不一致状态下新建 Grant 后 enroll 兑换失败（签发前校验账本序号与 DB 水位必须完全相等），不会产生新身份。
5. 管理面可见：`GET /api/admin/identity/nodes` 该节点 `integrity_ok:false`/`auth_mode:"integrity_error"`；证书列表中受影响证书状态 `unavailable`。
6. 唯一受支持的向前修复：`POST .../manage {"action":"reconcile",...}` 把 fence 限制模式同步回 DB（只收紧、不放宽）。**注意落差**：撤销账本回放（内部 `ReconcileRevocationsFromLedger`/`ReestablishRevocationTrust`）在本 SHA 没有 HTTP/CLI 入口，操作者无法通过受支持操作把旧库水位追平账本；因此旧库单独恢复的终局是「保持拒绝、改用同点完整备份恢复」，不要手改 `pki_revocation_watermarks` 或删账本凑一致。R8 报告应把这一条记为已知限制/待补入口，而不是现场绕过。

### 7.5 恢复后收尾核对

- 模式/证书/Grant 状态与备份登记一致，`integrity_ok` 全 true；测试 Agent 重连与自动续期正常（观察一次续期或至少确认 `current_serial` 未被旧库带回已退役序列号）。
- 票据 `key_id` 不变（变了说明票据私钥没恢复对，Agent 运维操作会被拒，须按 OPERATIONS 重新分发公钥——但 mTLS 身份里固定的票据公钥冲突会先拒绝，先停下查因）。
- 清理隔离实例与副本中的私钥材料；备份登记更新恢复演练结果与时间。

## 附：常见失败速查

| 现象 | 先查 |
| --- | --- |
| Hub 启动即退 | mTLS 三变量是否齐全；`$PKI_DIR/$TLS_DIR` 属主/0700/0600/符号链接；ServerAuth 叶 EKU 是否只有 serverAuth、链是否混入 ClientAuth CA |
| 日志 `PKI is disabled` | `PIEROPS_PKI_DIR` 没进容器（overlay 没叠加或 `.env` 路径错） |
| 建 Grant 503 | PKI 未启用或非受管目录模式（静态三文件模式不开注册） |
| 建 Grant/manage 401 | `X-2FA-Code` 头缺失/过期；或把码放进了 JSON 体（严格解码拒绝） |
| enroll 401 统一错误 | Grant 过期/已消费/已撤销、endpoint 非纯 HTTPS origin、管理 CA 不对（`--ca-cert`）、时钟偏差；不要换目录重试，先查 Grant 状态与审计 |
| Agent mTLS 连不上 | endpoint 指到了管理端口而非机器端口；SAN 不覆盖主机名；`--server-ca-cert` 用错 CA（管理 CA ≠ ServerAuth CA）；配置来源被 env/文件覆盖；证书过期且无候选 |
| identity 列表 `integrity_error` | DB 与 fence/账本不一致（多为旧库恢复）；按 7.4 处理，禁止删 marker/改水位 |
