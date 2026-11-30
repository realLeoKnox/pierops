# PierOps 备份、恢复与升级说明

面向单 Hub（Docker Compose 或本机二进制）与多台 Linux Agent 节点的日常运维与回滚演练。

## 1. 需要备份的 Hub 数据

默认 Compose 数据卷 `pierops-data`（容器内 `/app/data`，本机脚本为 `hub/data/`）包含三类持久化资产：

1. **主数据库**（`komari.db` 及 WAL 文件）：节点列表、用户与受限授权策略、操作审计记录、终端录制元数据。
2. **Ed25519 操作票据私钥**（默认 `pierops-ticket-ed25519.key`，权限 `0600`，或由 `PIEROPS_TICKET_KEY_FILE` 指定）：用于签发所有运维操作票据。**妥善加密保存，勿提交 Git 或明文外泄。**
3. **终端会话录制文件**（`terminal-recordings/*.jsonl`，权限 `0600`）：仅含终端输出流与窗口缩放事件，不含原始键盘输入。

> **重要**：若丢失 `pierops-ticket-ed25519.key`，Hub 重启会重新生成新密钥对；此前所有配置了旧 `hub_public_key` 的 Agent 仍可上报监控，但运维操作会被拒绝，需将新公钥分发更新到各 Agent 的本机配置并重启 Agent。

### 备份步骤（Docker Compose）

为保证 SQLite 一致性，建议短暂停服或使用 SQLite 在线备份：

```sh
cd /opt/pierops
docker compose stop hub
docker run --rm -v pierops_pierops-data:/data:ro -v "$(pwd)/backups:/out" alpine:3.21 \
  tar -czf "/out/pierops-backup-$(date -u +%Y%m%dT%H%M%SZ).tar.gz" -C /data .
docker compose start hub
```

### 恢复演练（隔离目录/端口）

先在独立 Compose 项目与端口验证恢复包，再替换正式数据卷：

```sh
docker volume create pierops-restore-test
docker run --rm -v pierops-restore-test:/data -v "$(pwd)/backups:/in:ro" alpine:3.21 \
  tar -xzf "/in/<备份文件名>.tar.gz" -C /data
```

检查恢复后的 `/app/data/pierops-ticket-ed25519.key` 权限为 `0600` 且属主与容器内 `pierops` 用户匹配；启动后核对启动日志里的 `key_id` 与原公钥指纹一致，登录确认节点、授权策略、历史审计与终端回放完整可读。

## 2. 升级与回滚

### 升级顺序

1. **先备份 Hub 数据卷**（见上文）。
2. **先升级 Hub**：拉取目标提交，构建并重启 Hub 容器，确认健康检查 `healthy` 且日志打印预期 `Ed25519` 公钥指纹。
3. **再分批升级 Agent**：
   - 使用 `make agent-linux` 生成的静态包或目标提交编译的二进制，核对 `SHA256SUMS`；
   - `systemctl stop pierops-agent` → 替换 `/usr/local/bin/pierops-agent` → 核对 `/etc/pierops/agent.json`（确认 `node_uuid`、`hub_public_key` 与所需能力开关）→ `systemctl start pierops-agent`；
   - 观察日志确认 `Basic info uploaded successfully` 与 `WebSocket connected using v2 protocol`。

### 回滚

- **Hub 回滚**：切回上一稳定提交（或保留的旧镜像标签），恢复对应时间点的数据卷备份并启动；只要 Ed25519 私钥文件不变，Agent 无需改配置。
- **Agent 回滚**：停止服务，换回旧二进制并重启。重启会生成新的进程会话标识（`epoch`），重启前未消费的旧操作票据自动失效。

## 3. 安全与审计入口速查

| 页面 / 接口 | 权限 | 用途 |
| --- | --- | --- |
| `/api/admin/dashboard/ui` | `owner` / `operator` / `viewer` | PierOps 自研节点实时总览（在线状态、CPU/内存/磁盘/网络、Ed25519 策略 v3 与本地能力） |
| `/api/admin/ops/ui` | `owner` / `operator` / `viewer` | PierOps 自研受限账户运维工作台（文件浏览、受控建目录/删除二次确认、远程命令） |
| `/api/admin/docker/ui` | `owner` / 获授 `docker.read` 或 `docker.write` 账户 | Docker 管理视图（只读详情/stats/有限日志；有 `docker.write` 时支持短 ID 二次确认启停/重启） |
| `/api/admin/access/ui` | 仅 `owner` | 账户与节点动作授权管理 |
| `/api/admin/audit/ui` | 仅 `owner` | 操作审计检索、CSV/JSON 导出、终端录制回放与按天数清理 |
| `/api/admin/access/signing-key` | 仅 `owner` | 查询当前 Hub Ed25519 公钥与指纹 |


## P10.4 身份运维更新（2026-11-29，Codex）

新增 owner 机器身份中心 `/api/admin/identity/ui`。升级后 Legacy 仍可监控/诊断，但敏感运维必须通过已确认 mTLS 机器身份，先选测试节点迁移验证，不能假定旧操作通道保持原权限。独立 Listener 默认禁用；Docker overlay、可信 CA 分离、原 UUID 迁移及故障恢复步骤见 [MTLS.md](MTLS.md)。

备份/恢复必须将 SQLite、在线 PKI Generation/Issuing key、PKI 独立撤销账本及水位、认证 fence（含永久模式与旧序列号截止）分别识别；不能一起回滚独立状态来迁就旧数据库。丢失账本或权限错误会拒绝认证，owner 的 reconcile 只将外部限制复制回数据库。Root 私钥保持离线。Agent 身份备份视为私钥材料，受保护并按证书生命周期销毁；删除文件不承诺清除快照/SSD 的历史副本。

当前仅单 Hub、Unix 安全存储，不能启动共享相同状态的多个副本。客户端身份全部过期且没有有效候选/备份时，必须停止，不能用旧 Token 自动续期；同 UUID 全自动灾难恢复安装器不在 P10.4 范围。控制面证书撤销不自动删除 WireGuard Peer，需要另外显式处理数据面授权。

## 2026-11-29 审计修复升级注意

- 先在隔离环境备份/演练，再升级 Hub，随后升级 Agent。旧 SHA-256/bcrypt 在成功登录后改写为 Argon2id；未登录的旧账户不会凭空完成重哈希，可通过受控改密迁移。新摘要不兼容旧 Hub。回滚需单独制定数据库恢复方案，不能回退 PKI 撤销账本/认证 fence 来迁就旧库。
- 登录哈希最多四个并发，每个约 64MiB，容器应预留额外约 256MiB 哈希预算和正常 Hub 工作内存。HTTP 登录同时最多四个；IP 0.5 次/秒（突发12）、账号0.1次/秒（突发6）、全局3次/秒（突发24）。429 带 Retry-After；内存限额重启重置，不是持久封号或分布式配额。
- RPC 整批最多32条；正文准入、调用数量与身份额度独立。调用级 IP/principal 各20次/秒、突发64，全局200次/秒、突发256；不要通过无限重试回避429。旧脚本须拆分大批量，按错误结果退避。
- 反向代理必须由 `PIEROPS_TRUSTED_PROXIES` 明确列出真实代理 IP/CIDR；默认不信转发头，禁止 /0。仅可信来源的单个 X-Forwarded-Proto=http/https 参与 Secure Cookie 判断。代理覆盖而非追加客户端伪造转发头；保持浏览器原始 Host，公开端使用 HTTPS。错误配置会使所有用户共用代理 IP 限额或影响 Cookie。
- 主题切换与登出改 POST；手写工具在无 Origin 时发送 application/json 或 X-Requested-With: PierOps，敏感会话请求附 X-2FA-Code。浏览器跨站拒绝检查不因关闭可选 CORS 而关闭。
- 升级 Agent 后诊断快照不再捕获密钥，Hub 对旧 Agent 返回也脱敏；旧 Agent 升级前仍可能发送原始配置至 Hub。运行配置和 mTLS 身份文件不应被放进截图/日志/问题反馈。
- 默认插件关闭，启用插件相当于信任其具有 Hub 进程全部权限；owner SQL 管理能力仍存在并要求二次验证。此轮没有新增插件沙箱、TOTP 全局消费或 release 签名，不把这些事项描述为已完成。


## 2026-11-30 配置密钥装载框架（未启用）

新增装载库要求独立预置 owner-only 目录、标准 Ed25519 PKCS#8 私钥/PKIX 公钥、完整带外配置 KeyID；Hub 另需完整票据/CA/发布公钥清单用于拒绝复用。读取不会初始化密钥或目录。当前尚无支持该库的正式启动开关、信任分发或轮换流程，因此不要仅凭放置密钥文件就启用配置服务。全部本地验证使用临时测试键，未生成或改动正式 CA、VPS 配置。详见 PROVISIONING 的 E5 章节。


## 2026-11-30 配置外部水位（显式库，未接启动）

配置受保护 Store 要求预置独立 0700 目录、受保护 InstanceID、当前配置 signer 和文件 SQLite WAL/FULL。只能在空配置历史上显式初始化，不迁移已有配置历史；打开缺失/损坏水位时不自动重置。水位目录必须在数据库目录外，并由运维从同一次数据库/卷快照回滚中分离；目录不同本身不能保证独立性。当前没有可直接启用的环境开关或 Docker Compose 配置项。

发生 pending 与旧数据库不一致时不要删除 pending、降低 sequence 或重新生成水位：这可能是在掩盖数据库回滚。当前只支持数据库匹配 pending 时自动向前确认，其他情形停止服务，人工可信恢复/迁移工具仍待开发。watermark 不包含完整配置，不能拿它重建丢失的配置和审计。单目录只允许一个活动 owner，不支持 HA。全历史哈希扫描的规模成本和真实断电恢复未验收；详见 PROVISIONING E6。


## 2026-11-30 配置离线工具

`make config-tool` 生成独立 pierops-config；init/recover 要求受保护部署清单和精确实例确认，check 使用只读数据库连接且不会确认 pending 或创建缺失锁。它不读取 Root CA 私钥、不生成密钥、不重置水位，也不启用 Hub 配置服务。Docker 工具使用独立 Dockerfile，运行时密钥只读挂载、数据/水位独立挂载，支持非 root/无网络/只读根目录 smoke。实际操作前停止相同水位 owner，确保独立备份边界，详见 [CONFIG-TOOL](CONFIG-TOOL.md)。

### E8/E9 可选配置运行时

Hub 通过本地 PIEROPS_PROVISIONING_MANIFEST 显式启用已初始化的受保护清单；未设置默认关闭，设置错误启动失败。正式接线要求 managed PKI、专用 mTLS、显式 ServerAuth 根，实际收集历史 CA/票据/ServerAuth 公钥核查配置用途隔离；不生成钥匙、创建 Fence 或导入历史。

Linux Agent 使用 --provisioning-manifest（或 AGENT_PROVISIONING_MANIFEST）与已确认 mTLS。清单/固定公钥/状态分别私有，活动模式另需独立外部水位，全部不得落在远程文件根内。先显式 config-init，再正常启动。配置循环串行、带抖动、有界退避，复用自动续期客户端；关闭时取消并释放锁。过期活动监控覆盖回到本次启动的本地间隔，接受水位保留；本地可信状态损坏不得删文件重试。详见 PROVISIONING 与 CONFIG-TOOL。

E10 增加 owner 只读活动状态面板；候选 ACK、活动自报和签名有效期分别显示。Hub 重启后心跳未知/超过10分钟按陈旧处理，需要 Agent 重新报告。状态变更持久审计、相同状态不反复写入；最近心跳不属于可恢复的可信持久状态。50节点/较长历史建议先配置60秒以上同步周期，具体成本见 PROVISIONING-PERFORMANCE-2026-11-30；合成测量不等同生产容量。P10.4旧实机到期记录仍需负责人核查，本轮不访问节点。
