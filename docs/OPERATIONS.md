# PierOps 备份、恢复与升级说明

面向单 Hub（Docker Compose 或本机二进制）与多台 Linux Agent 节点的日常运维与回滚演练。

## 1. 需要备份的 Hub 数据

**RC1 恢复前置条件**：以下数据卷示例只覆盖基础数据。先核对实际 Compose 项目、卷名和所有独立挂载，确保源卷存在且有预期内容，不能以新建空卷的归档作为有效备份。启用机器身份或配置管理时，还须按 [mTLS](MTLS.md)、[PKI](PKI.md) 和 [配置管理](PROVISIONING.md) 逐项清点密钥、证书、信任状态、独立撤销账本及外部 Fence。独立保管并验证恢复，不得将水位随旧库一起回退。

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

仅在独立 Compose 项目、空白测试卷和隔离端口验证恢复包，禁止直接覆盖正式数据卷。还原前隔离外发和正式节点，在所有恢复实例启动前设置 `PIEROPS_FABRIC_PAUSED=true`。后台暂停不替代网络隔离。示例结束后仍需核对身份与配置状态：

```sh
docker volume create pierops-restore-test
docker run --rm -v pierops-restore-test:/data -v "$(pwd)/backups:/in:ro" alpine:3.21 \
  tar -xzf "/in/<备份文件名>.tar.gz" -C /data
```

检查恢复后的 `/app/data/pierops-ticket-ed25519.key` 权限为 `0600` 且属主与容器内 `pierops` 用户匹配；启动后核对启动日志里的 `key_id` 与原公钥指纹一致，登录确认节点、授权策略、历史审计与终端回放完整可读。

### Clarity 候选 dc321e8 的恢复范围

| 来源 | 能恢复什么 | 使用限制 |
|---|---|---|
| 管理端标准 ZIP | 默认主库、包中存在的本地指标库、图标、字体、主题与插件等白名单项 | 受管目录按整个顶层目录替换。缺席项原样保留。只在可信、同实例同版本的隔离克隆使用，不将身份、票据、录制放进受管目录 |
| 自动 pre-restore、upgrade 归档 | data 中除 backup 目录与待恢复包外的可归档文件。升级时外部主库另存为 external-main.sqlite | 可能含私钥和录制，仅供受控离线恢复，禁止当作 Web 上传包。外部卷、独立账本和远端指标另备份 |
| 停写分域备份 | 兼容版本的完整数据及单独挂载，含独立身份与水位 | 作为业务回退依据。跨域一致性须逐项验证 |

上传与启动均检查标准标记、路径、大小、SQLite 完整性和主库核心列。主库限定默认路径。两个 SQLite 快照分别生成，不能保证跨库同一时点。结构检查不验证来源、业务数据或跨版本迁移兼容性。主库内也有敏感信息，ZIP 按密钥材料保管。预留解包、归档和迁移空间，升级前停止其他写入者。

恢复只清除被替换数据库对应的 WAL、SHM 与回滚日志。普通替换失败尝试逆序还原，多文件替换不保证断电原子性。启动报错时先停机保全卷、待恢复包和归档。看到 `data/backup/.restore-in-progress` 时禁止直接清标志重启，按标志指向的快照核对现场，再用可信完整备份在新隔离卷演练。升级快照在首次应用迁移前生成，仍可能包含 SQLite 打开和检查点操作造成的物理变化。

## 2. 升级与回滚

### 升级顺序

1. **先完成分域备份和隔离恢复演练**（见上文）。
2. **先升级 Hub**：拉取目标提交，构建并重启 Hub 容器，确认健康检查 `healthy` 且日志打印预期 `Ed25519` 公钥指纹。
3. **再分批升级 Agent**：
   - 使用 `make agent-linux` 生成的静态包或目标提交编译的二进制，核对 `SHA256SUMS`；
   - `systemctl stop pierops-agent` → 替换 `/usr/local/bin/pierops-agent` → 核对 `/etc/pierops/agent.json`（确认 `node_uuid`、`hub_public_key` 与所需能力开关）→ `systemctl start pierops-agent`；
   - 观察日志确认 `Basic info uploaded successfully` 与 `WebSocket connected using v2 protocol`。

### 回滚

- **Hub 回滚**：仅当上一版本已验证可读取当前库、身份账本、配置水位和策略时，才可按预案切回旧二进制或旧镜像。恢复历史数据属于单独的灾难恢复操作。遇到撤销记录或外部水位不一致，保持隔离并停止，禁止重置可信状态来启动。仅保留票据私钥无法证明兼容。
- **Agent 回滚**：先验证旧版兼容当前身份、配置和本地策略，保留 Agent 持久状态与独立 Fence，再停止服务、换回旧二进制并重启。重启会生成新的进程会话标识（`epoch`），重启前未消费的旧操作票据自动失效。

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

## 2026-12-01 · Secure Provisioning 的部署、维护与恢复

以下为配置域的最新补充，不用早期数据库备份步骤重置信任或独立水位。完整命令/清单/离线容器见 [CONFIG-TOOL](CONFIG-TOOL.md)，配置服务仍默认关闭；Hub 原 Docker 方式保留，不要求 Agent 使用容器。

首次启用：管理员独立准备/固定配置签名键和完整公钥 KeyID，与票据/CA/ServerAuth/发布键分开；Hub 对已有实际主库离线 init 独立 Fence，Agent 对已注册不可变 UUID 显式 config-init，确认私有目录0700/文件0600与远程文件根隔离。Hub 与 Agent 清单显式指定已有状态；正常启动不初始化/重置。先在隔离目录/端口验收，再由负责人安排真实部署。升级先 Hub 后 Agent，旧 Agent 的新增本机自报字段显示未知。

日常发布：Identity Center 读发布依据/信任/有效期和机器自报 → 编辑两个监控参数 → 未签名预演/差异复核 → 完整 UUID/二次验证 → 新 revision 发布。成功后分别观察候选 ACK、活动自报/心跳、实际监控行为；单纯签名/ACK/页面成功不保证当前应用。回退复制旧参数生成新 revision，禁止回滚数据库/信任快照或重放旧签名。

计划换钥：停止 Hub/目标 Agent，trust-plan 审核新公钥及旧键状态，带外确认草稿 SHA-256/实例/预期 generation/理由后 trust-update；按节点 trust-export，经独立可信渠道交付策略/摘要，Agent config-trust 确认 UUID 和旧 generation。Hub 选择新 active 私钥但保持原 trust_id，Agent 原固定公钥/UUID/接受水位不变，再启动并检查新 revision/自报信任。配置私钥不签信任策略；文件摘要不证明来源。退役/撤销键只能验证已独立登记的确切历史。

密钥泄露：通过独立管理员离线更新把受影响键 revoked，选择独立新 active 并分发明确授权策略；核对原历史摘要，未知回溯签名拒绝，不能让泄露键“自签”新根。未更新的离线旧节点无法即时撤销本地已有信任，必须安排带外更新；Hub 对当前不再授权的旧活动不呈现为有效。配置、TLS/CA/票据是分开的轮换流程，互相不能替代。

长离线：正式 Agent 自动进入有界分段恢复，受保护预算/进度可重启继续；中间页不接受/不应用，末版有效且完整分支通过才提交。预算耗尽、目标过期、信任改变、分叉或状态损坏时保留原水位：停 Agent，用 config-check 只读诊断；只有已核实 pending-forward 可以显式 config-recover。重新尝试非接受进度须复核其完整摘要并以 config-discard-progress 留理由记录，不能清 accepted/active/trust/Fence/identity。缺少可信 anchor/材料时停住并人工审查，不通过 --force 重建。

备份分域：Hub 主库/完整配置及信任审计、受保护部署清单/配置键、独立外部 Fence，Agent 身份/原固定公钥、accepted/active/trust/recovery 原证据页、独立 Fence，都需要明确保管。私钥/DB/真实清单禁止入 Git；公开策略虽不含私钥，也必须可信交付。不要把主状态与独立 Fence 当作同一例行快照一起回退；恢复旧 SQL 不能回退外部可信点。工具输出失败可能在事务已提交后，先 check/新文件名 export 确认，不重置。root 协调回退全部状态仍无法检测。

容量从单组织5–50节点、较长历史60–120秒同步周期起步，参考 [实测](PROVISIONING-PERFORMANCE-2026-12-01.md)，不要按Store合成P95承诺实际公网容量。真实环境旧验收叶证书原定2026-12-02 14:02:14（UTC+8）、Issuer/ServerAuth约12月6日到期；当前仓库未见后续实机续期证明，负责人须核查，本轮不连接服务器。

## Linux 验收产物 · 2026-12-17

在 Actions 的 Release Linux Agent & Net-Helper 工作流中选择目标 main 提交，或手动选择待验证分支。下载名为 pierops-linux-完整提交号 的 Artifact，保留 14 天。只有推送 v 标签会发布正式 Release。验收包与标签发布的文件布局不同。仅在同一提交 CI 成功后安排部署。

1. 先核对仓库、完整提交和 Actions 任务。下载解压后在包含两个 tar.gz 的目录执行 `sha256sum -c SHA256SUMS`。校验清单用于检查损坏，不替代可信来源。
2. 根据 `uname -m` 选择 x86_64 对应 amd64、aarch64 对应 arm64。解压选定包到独立空目录，在包内再次执行 `sha256sum -c SHA256SUMS`，核对 BUILD.json 提交与工具链。macOS 可使用 `shasum -a 256 -c SHA256SUMS`。
3. 记录现有服务版本、二进制摘要与可用回退副本。保留节点身份和本地策略。Helper 独立审查，不因包中包含它而开启新能力。逐机核对重连、证书、实际进程文件摘要和 Peer。验收时分别记录 Agent 与 Helper。
4. 本地可在目标提交执行 `make agent-linux`，输出位于 bin/releases/pierops-acceptance-短提交号。仅使用 Git 归档的已提交输入，工作目录中的额外配置不会打包。构建时间等字段会使独立构建的压缩包摘要不同。

## Fabric 隔离验收与回收

使用[逐机清理规范](acceptance/FABRIC-CLEANUP.md)登记运行前基线、测试账号和进程权限。验收结束后分别核对接口、策略规则、各路由表、nftables、自动重启、凭据副本与共享资源。Helper 拒绝接管时保留现场，先确认所有权。恢复测试库前按 [Fabric 暂停说明](FABRIC.md)隔离出站并暂停所有 Hub 实例。

## 同一提交的 Hub 和 Linux 节点候选产物

以下步骤用于获准后的隔离构建机。需要可信的完整检出、Python 3.9+、Git、Go 和可用的本地 Docker 引擎。确认 Docker 上下文指向构建机。先固定候选提交，记录完整 SHA、工具链与架构。用同一份检出完成所有步骤，构建期间不要切换分支。

1. 执行 `make hub-candidate`。先运行不依赖 Docker 的清单回归，再按 HEAD 归档 Dockerfile.hub、.dockerignore、hub 和 scripts。相关已跟踪文件有改动即停止，未跟踪的本地文件不进入归档。Docker 构建仍需获取基础镜像、固定版本的前端及依赖。默认不编入通知，不启动容器，不推送镜像。保留构建日志中的实际工具链信息。
2. 记录命令输出的本地镜像 ID、标签和 `bin/releases/pilot-提交前缀-随机批次号/BUILD.json`。只有清单核对通过的产物才可进入下一步。构建后核对失败时，按批次标签记录并检查残留镜像。本地镜像 ID 与镜像仓库分发摘要是不同标识。默认 Compose 仍使用 dev 镜像，候选工具不替换它。若需跨机传输，另行记录导出文件摘要，在目标端重新核对加载后的完整镜像 ID。
3. 执行 `make agent-linux`，按上节核验压缩包与包内 SHA256SUMS。选取已解压的 Agent 包。以下命令中的路径替换为两份真实清单。在同一 HEAD 与持有候选镜像的 Docker 上下文中执行。

```sh
python3 scripts/package-hub.py --verify /path/to/hub/BUILD.json --agent /path/to/agent/BUILD.json
```

核对本地镜像的完整 ID、版本标签、通知选项、Linux 架构与运行用户。传入 Agent 清单时另核对项目、阶段、完整提交和支持的 Linux 架构。允许 Hub 与节点使用不同架构。通知专用隔离构建须显式执行 `python3 scripts/package-hub.py --notifications`，核对时也加同一选项。首轮试跑采用默认构建。

清单只提供版本比对，不提供签名、可复现构建证明或运行健康证明。不得用清单替代产物来源、Agent 与 Helper 文件摘要、启动后实际镜像、备份与回退演练的核验。
