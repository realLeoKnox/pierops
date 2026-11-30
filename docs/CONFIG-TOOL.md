# 配置初始化与离线诊断工具

状态：2026-11-30，工具源自 P10.5-E7，正式可选接线见本文末及 PROVISIONING E8–E10。`pierops-config` 只管理配置域的独立水位，不启动 Hub/Agent，不监听端口，不生成密钥或 CA，不应用配置，也不重置信任。正式 Hub 可通过本地 PIEROPS_PROVISIONING_MANIFEST 显式启用已有受保护状态；compose.yaml 默认不启用。首次使用应针对独立验收环境，尚不能据此宣布配置服务生产可用。

## 构建与命令

```sh
make config-tool
bin/pierops-config --help
bin/pierops-config check --manifest /absolute/keys/deployment.json
bin/pierops-config init --manifest /absolute/keys/deployment.json --confirm-instance example-instance
bin/pierops-config recover --manifest /absolute/keys/deployment.json --confirm-instance example-instance
```

`init` 和 `recover` 必须与清单中的 InstanceID 精确确认。InstanceID 是非秘密部署标识，不能拿 Token 或密码充当它。工具输出不包含路径、配置正文、指纹或密钥。运行前停止使用同一水位目录的 Hub owner；诊断也需要已有的独占锁，不能绕过活动进程。

| 命令 | 行为 |
| --- | --- |
| init | 只打开已存在的 Hub SQLite 文件，要求 Client 表存在、配置历史/审计为空、独立目录为空；显式迁移配置表并初始化水位。不会创建缺失数据库或收编既有配置历史 |
| check | 使用 mode=ro 数据库连接和只读方式打开已有 fence lock；只检查，不迁移、初始化、确认 pending 或修复。缺少锁时也不创建 |
| recover | 只调用已实现的向前恢复；不迁移、不降低水位、不清除与旧数据库不匹配的 pending |

`check` 的只读指业务数据库内容和水位内容不变。SQLite 可能维护 WAL/SHM 辅助文件；工具不会使用 `immutable=1` 忽略当前 WAL。文件系统强制只读的挂载还需要可读取的一致 WAL 状态，不能靠关掉验证或忽略 WAL 绕过失败。恢复工具不能从摘要重建丢失的配置；模糊旧状态仍需后续人工可信恢复流程。

退出码：0 为 ready 或帮助；1 为输入/权限/写操作拒绝；2 为命令参数或写确认错误；3 为诊断未就绪。检查输出的 state 可能为：

| state | 含义 |
| --- | --- |
| ready | 数据库内容、marker 与已确认外部水位一致 |
| forward_recovery_available | 数据库已匹配 pending，check 不修改；可用显式 recover 向前确认 |
| blocked_pending_old_database | 外部存在 pending，数据库仍匹配旧版；禁止自动抹除意图 |
| blocked_mismatch | 数据库摘要/marker/外部状态不一致，或检查失败 |
| unavailable | 无法安全读取/锁定输入；包括活动 owner、缺失/不安全文件等 |

序列字段未知时为 null，不能把未知状态当作序列 0。ready 不意味着配置已应用、候选仍有效或节点遵守策略。

## 受保护部署清单

清单和私钥只能放在受保护目录，不能加入 Git 或 Docker 构建上下文。目录 owner-only，清单/私钥 0400 或 0600；数据库目录 owner-only，数据库文件不可被组/其他用户访问。所有路径使用绝对路径。水位目录必须与数据库目录分开，并从同一次数据库/卷快照恢复中排除。

下面是字段示意，预期 KeyID 必须替换为独立核验的完整配置 KeyID。示例保留 inventory_complete=false，因此不能直接启用：

```json
{
  "version": 1,
  "database_path": "/app/data/komari.db",
  "key_directory": "/config",
  "signing_key_file": "configuration-private.pem",
  "expected_key_id": "<独立核验的 config-ed25519-sha256:完整64位摘要>",
  "instance_id": "example-instance",
  "fence_directory": "/fence",
  "ticket_key": {"directory": "/config", "name": "ticket-public.pem"},
  "ca_keys": [
    {"directory": "/config", "name": "root-public.pem"},
    {"directory": "/config", "name": "issuing-public.pem"}
  ],
  "release_keys": [],
  "inventory_complete": false
}
```

- 私钥为 Ed25519 PKCS#8 PRIVATE KEY；各用途公钥为 Ed25519 PKIX PUBLIC KEY，不能直接填证书。可信运维需收集 Root、在线和历史 Issuer、票据及所有已存在发布公钥，不需要离线 Root 私钥。
- 确认完整后由可信运维将 inventory_complete 设为 true；这是调用方声明，不能证明清单事实上完整。工具仍逐个检查文件和格式，并拒绝配置键用途复用或错 pin。不能从待信任文件或 Enrollment 自动计算并接受预期值。
- 清单最多 4096 字节，CA/发布引用各最多 32 个；拒绝未知/重复/大小写别名字段、额外 JSON、相对路径或不完整声明。失败不回显原输入。
- 数据库必须预先为 WAL；工具连接使用 FULL 同步，不自动改变数据库 journal mode 或 Hub 的运行配置。文件不存在直接失败，不生成空库。

## Docker 工具镜像

```sh
docker build -f Dockerfile.config-tool -t pierops-config:dev .
docker run --rm --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges pierops-config:dev --help
```

独立 Dockerfile 不构建 Dashboard，没有端口或 Hub 启动入口。默认非 root 用户与现有 Alpine Hub 的用户创建方式相同；挂载 owner/UID/GID 仍须与实际 Hub 部署一致，必要时显式指定同一个非 root 用户，不能靠开放目录权限解决失败。

只读诊断挂载示意，三个 host 目录都应在源码仓库外：

```sh
docker run --rm --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges \
  --mount type=bind,src="$KEYS_DIR",dst=/config,readonly \
  --mount type=bind,src="$DATA_DIR",dst=/app/data,readonly \
  --mount type=bind,src="$FENCE_DIR",dst=/fence,readonly \
  pierops-config:dev check --manifest /config/deployment.json
```

显式 init/recover 需要数据库和水位挂载可写，密钥目录仍只读，容器 root filesystem/网络/能力限制保持不变，并传精确 --confirm-instance。不要对正在运行的 Hub 做初始化/恢复，也不要把水位与数据库一起恢复到同一旧快照。根目录 data/cache 已加入 .dockerignore；工具镜像不包含任何实际清单、数据库或密钥。

## 当前验证边界

本机已验证工具命令、真实文件权限、只读 SQL 拒绝写入、确认门禁、特殊路径字符、pending 诊断不修复、向前恢复和旧数据库拒绝。另有隔离测试把受保护清单装载、Store、管理发布与真实 mTLS 拉取/ACK 串通，保留原身份/票据边界；配置数据库与既有 PKI fixture 隔离，测试不清理此前身份库记录。

本机 Docker 引擎不可用，容器构建及非 root、无网络、只读 root、drop-all 能力的启动 smoke 交给本次远端 CI。该 smoke 不等同真实挂载数据卷或生产 Docker 验收；结果以对应 CI 为准。跨密钥升级、人工信任重建、历史导入、实际应用和自动调度仍未实现。

### Agent 活动模式初始化（E9）

Hub 的 pierops-config 不操作 Agent 文件。Agent 受保护清单可显式设置 apply_monitoring=true 与 fence_directory；使用 Agent config-init，同时初始化空候选状态和独立空水位目录。两个目录均预创建0700，公钥单独固定；必须确认已注册 UUID。正常启动不做任何初始化、导入或水位重置。旧候选状态不能静默升级；pending+旧文件不能自动消除。不要将 Agent 外部水位和候选目录放入同一常规快照恢复集合。独立水位不能检测 root 协调恢复全部状态。

E10 没有增加新初始化/恢复命令或数据库迁移。活动状态变更使用 config.active 独立审计域并受已有外部摘要保护；出现此类事件后不能只回退到未识别该域的旧 Hub 二进制。工具不能把 ready/已有候选回执解释为当前已应用，活动/新鲜度应通过独立 owner 查询与实际行为验收判断。
