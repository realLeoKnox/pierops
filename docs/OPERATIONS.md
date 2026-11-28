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
