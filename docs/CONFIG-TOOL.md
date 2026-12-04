# 配置初始化与离线诊断工具

2026-12-04 修复版：`Dockerfile.hub` 同时打包匹配运行时的 `/app/pierops-config`。优先停止 Hub 后用相同 Compose 挂载与非 root UID 运行离线工具，不直接访问 Docker 私有存储目录或放宽其祖先权限；具体步骤及固定错误阶段码见 [复验指南 §1](ACCEPTANCE-RETEST-2026-12-04.md#1-修复版-hub-容器及-provisioning-工具)。旧章节描述此前版本的实际情况，不表示旧镜像中已经包含工具。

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

## 实机启用摩擦与前置条件（`F-PROV-01`，2026-12-04）

2026-12-04 的公网五节点验收在真实 Docker 部署上完整走通了“默认关闭 → 显式启用”：独立配置签名密钥与票据/CA 密钥用途分离校验、清单与离线 Fence 初始化（`init`/`check` 均 `state=ready`）、Hub 启用与 Agent 侧固定信任。每一步拒绝都是 fail-closed，未发现可绕过点；但启用仪式对 Docker 部署的摩擦显著，下次启用按以下前置条件准备：

- **在宿主机而不是 Hub 镜像里执行工具**：官方构建为 CGO 动态链接二进制，在精简的 Hub 运行时镜像（Alpine）内缺动态加载器，无法直接运行。需在宿主机以与 Hub 容器相同的数值 uid 运行已构建的 `pierops-config`（`init`、`check` 同理）。
- **数据库路径的穿越权限**：清单中的 `database_path` 常落在 `/var/lib/docker/...` 卷路径下，运行用户需要对沿途目录具备执行（穿越）权限；只给数据库文件本身权限不够。
- **祖先目录不得有组写位**：数据库目录及其祖先带 `g+w` 会被拒绝，需要先收紧。
- **清单与水位目录须专属**：清单必须置于独立的 `0700` 目录、文件 `0400/0600`；Agent 侧清单同理，候选目录与独立水位目录均需预创建 `0700`。
- **错误信息刻意不透明**：所有失败只返回同一句通用错误，排障需依赖 `strace` 与源码，无法靠提示定位失败类别。

以上均为可运维性问题，不改变工具的安全姿态；正式启用建议配一份官方 runbook 与分项布尔自检输出（在不泄露路径、指纹与配置正文的前提下指明失败类别）。

## 当前验证边界

本机已验证工具命令、真实文件权限、只读 SQL 拒绝写入、确认门禁、特殊路径字符、pending 诊断不修复、向前恢复和旧数据库拒绝。另有隔离测试把受保护清单装载、Store、管理发布与真实 mTLS 拉取/ACK 串通，保留原身份/票据边界；配置数据库与既有 PKI fixture 隔离，测试不清理此前身份库记录。

本机 Docker 引擎不可用，容器构建及非 root、无网络、只读 root、drop-all 能力的启动 smoke 交给本次远端 CI。该 smoke 不等同真实挂载数据卷或生产 Docker 验收；结果以对应 CI 为准。跨密钥升级、人工信任重建、历史导入、实际应用和自动调度仍未实现。

### Agent 活动模式初始化（E9）

Hub 的 pierops-config 不操作 Agent 文件。Agent 受保护清单可显式设置 apply_monitoring=true 与 fence_directory；使用 Agent config-init，同时初始化空候选状态和独立空水位目录。两个目录均预创建0700，公钥单独固定；必须确认已注册 UUID。正常启动不做任何初始化、导入或水位重置。旧候选状态不能静默升级；pending+旧文件不能自动消除。不要将 Agent 外部水位和候选目录放入同一常规快照恢复集合。独立水位不能检测 root 协调恢复全部状态。

E10 没有增加新初始化/恢复命令或数据库迁移。活动状态变更使用 config.active 独立审计域并受已有外部摘要保护；出现此类事件后不能只回退到未识别该域的旧 Hub 二进制。工具不能把 ready/已有候选回执解释为当前已应用，活动/新鲜度应通过独立 owner 查询与实际行为验收判断。

## P10.5-F1：离线配置信任管理（2026-12-01）

配置签名私钥不具有信任变更授权。首版由独立的本地管理员带外授权：停止 Hub 和相应 Agent，确认实例/不可变 UUID、预期 generation、变更理由、完整策略 SHA-256；通过可信带外渠道交付**公开**策略及其摘要。摘要本身不证明来源。运行中持有原状态锁，离线工具不得绕过锁。

Hub 命令（占位路径，沿用 `init/check/recover` 的受保护部署文件和实际 PKI/ServerAuth/票据环境）：

```sh
pierops-config trust-plan --manifest /secure/hub/deployment.json \
  --confirm-instance INSTANCE --new-public-key /secure/keys/config-b-public.pem \
  --expected-generation 0 --old-state overlap --reason 'planned rotation' \
  --out /secure/export/rotation-draft.json
pierops-config trust-update --manifest /secure/hub/deployment.json \
  --confirm-instance INSTANCE --policy /secure/export/rotation-draft.json \
  --policy-sha256 FULL_DRAFT_SHA256 --expected-generation 0 --reason 'planned rotation'
pierops-config trust-export --manifest /secure/hub/deployment.json \
  --confirm-instance INSTANCE --node NODE_UUID --out /secure/export/node-policy.json
```

`trust-update` 不接受草稿自带历史凭证；在既有 Fence 保护的事务内，逐条复核数据库中的原始配置，绑定完整精确历史摘要，生成 `config.trust` 审计并递增 Fence。输出目录须独立且私有，文件以排他方式写入，不覆盖已有文件。`--out` 的写出失败可能发生在信任事务已提交后；保留状态，通过 `check` 及新文件名的 `trust-export` 判断/重新导出，禁止重置。未完成的 Fence 必须先通过原有显式 `recover` 处理，trust 命令不静默清理。

独立生成/审核新配置私钥后，Hub 部署文件的 `signing_key_file`、`expected_key_id` 指向 B；新增 `trust_id` 固定为最初 A 的完整配置 KeyID。该标识只绑定持久域，A 退役/撤销后不是授权根。Hub 启动必须使用策略中唯一 active 键，否则拒绝启用配置服务。旧私钥丢失时，可选择新私钥，固定原 `trust_id`，通过 `--root-public-key` 提供原固定公钥；工具仍须通过原数据库和独立 Fence，不新建/重置历史。

对现有非 active 键收尾，不再生成多余密钥：`trust-plan --key-id FULL_CONFIG_KEY_ID --state retired` 或 `--state revoked`，附相同实例/预期版本/理由/输出选项，再独立确认草稿摘要并 `trust-update`。retired 只能保持或撤销；revoked 不能复活；旧公钥和已登记历史不能被忘记。

Agent：

```sh
pierops-agent config-trust --manifest /secure/agent/provisioning.json \
  --identity-dir /secure/identity --server-ca-cert /secure/tls/server-ca.crt \
  --confirm-node NODE_UUID --policy /secure/export/node-policy.json \
  --policy-sha256 FULL_NODE_POLICY_SHA256 --expected-generation 0 --reason 'planned rotation'
```

Agent 策略须为该节点专属导出；generation 与配置 revision 独立。保留原固定配置公钥，原 UUID、accepted/active 和独立 Fence。受保护候选模式也可显式指定 `fence_directory`，但无独立 Fence 的旧候选状态不能直接安装信任更新；不能以删除状态重新初始化来迁移。两个监控参数以外的能力不会因换钥变更。

overlap 键可验证/使用当前配置但不作为 Hub 签发键；retired/revoked 只能验证独立授权的精确历史，不能继续授权活动覆盖。撤销旧活动后回到本机基础参数，保留 revision 水位并报告 `trust_update_required/configuration_key_untrusted`；已过期活动仍报告过期。不能仅凭旧密钥签名的 `issued_at` 信任未知历史。旧 Agent 不理解新信任策略/新键会拒绝新配置，须先带外更新程序和信任，禁止降级签名检查。

## P10.5-F2：长期离线与人工复核

原 `/api/agent/config/sync` 仍只允许最多 16 个连续后继。正式 Agent 遇到 409 时，在原 mTLS、机器身份/撤销/冻结 gate 内调用独立 POST `/api/agent/config/recovery`：绑定本机确切 anchor、固定 target revision/信封摘要、完整有序历史摘要、信任 generation 及每页 cursor/摘要。Hub 后续发布不移动已固定目标；不是跳过历史接受“最新签名”。普通配置签名不能替代带外信任更新。

每页最多 16 个后继并带原 anchor；逐条核验原签名和明确授权的退役/撤销历史，过期中间条目只作证据。最终目标须仍有效、当前可授权并满足本地策略，才能一次提交最终 candidate；只有其后原 Activate 流程可以应用。中间页不改变 accepted/active，不发送中间接受回执。原有效覆盖继续运行，过期仍回本机基础参数。

恢复进度 `recovery.json` 纳入 Agent 外部 Fence，原始页以完整 SHA-256 名称保存在同一私有目录；继续和重启均重验全部证据。预算：4096 个后继、64 MiB 原始页（含重复 anchor）、30 分钟、32 次累计失败/未完成尝试；每次请求先持久记账，成功页仅退还本次记账，不清除过去失败。单次后台最多 16 页/60 秒，单 HTTP 15 秒，外层身份确认/报告任务总时限 90 秒。预算或信任改变后停止自动恢复，保留接受水位。已完成/明确放弃的旧进度被持久替换后，仅清理旧受保护清单引用且摘要吻合的页；不扫描删除其他文件。

Linux Agent 离线工具，须先停止正式 Agent，所有命令都确认现有不可变节点 UUID：

```sh
pierops-agent config-check --manifest /secure/agent/provisioning.json \
  --identity-dir /secure/identity --confirm-node NODE_UUID
pierops-agent config-recover --manifest /secure/agent/provisioning.json \
  --identity-dir /secure/identity --confirm-node NODE_UUID --reason 'verified forward target'
pierops-agent config-discard-progress --manifest /secure/agent/provisioning.json \
  --identity-dir /secure/identity --confirm-node NODE_UUID \
  --progress-sha256 FULL_REVIEWED_RECOVERY_JSON_SHA256 --reason 'reviewed interrupted recovery'
```

- `config-check` 逻辑只读，不初始化或自动完成 pending；状态为 clean / pending_forward / pending_old_review_required / inconsistent_review_required。锁文件的打开不代表水位修改。
- `config-recover` 只完成本地实际摘要恰好等于独立 Fence pending 的**向前**提交，理由/时间/原序列及目标写入同一受保护 Fence 的恢复记录；pending-old、丢失文件、错域和任意旧快照不允许 force-reset。
- `config-discard-progress` 只在完整独立 Fence 成立时放弃非接受进度，要求已独立复核的完整进度文件摘要和理由。先持久记入恢复记录，才重建基于当前 accepted 的空进度；不降低 accepted、active、trust，不修改 UUID/身份/本机能力。每个 Fence 最多 32 条人工复核，耗尽后需要负责人审查，不静默截断审计。

信任更新途中进度绑定的旧 generation 不再匹配，先带外复核新策略及确切历史证据，再明确放弃旧进度并从原 accepted 重新同步。没有可信 anchor、独立信任材料或可验证向前目标时必须停住：从可信带外备份恢复所有必要证据，或由管理员撤销旧身份并建立明确的新机器身份；工具不承诺自动修复全部可信状态同时丢失。无独立 Fence 的遗留候选不能使用受保护恢复，禁止通过删除 accepted/Fence/identity 来迁移。

## P10.5-F3：轻量配置编辑、预演与发布

Identity Center 的“监控配置 · 草稿与发布”先显式读取依据，不随节点列表逐个拉取配置。显示目标 UUID、基础 revision、当前有效期、签发 KeyID、信任 generation/每键状态；本机基础参数、能力策略和活动参数都标注为**节点自报，可能陈旧**，无报告时为未知。

流程：读取依据 → 编辑未签名草稿 → 服务端 Preview → Review 差异 → UUID/复核确认 → Step-up → 签名 Publish。预演复用 owner、同源 JSON、节点授权，但不触发签名、发布或持久 revision；二次验证码只在最终发布发送，输入后清除，不保存在草稿/预演/持久审计中。服务端保留最多 128 份短期（最多 120 秒）不可变预演，随机 256 bit 引用绑定会话用户、节点、完整 proposal、信任 generation/签发键和期限；重启后预演失效，不能用旧预演绕过刷新。

新管理接口：

- GET `/api/admin/config/nodes/:uuid/context`：只读最近 20 版已核实原始参数、当前签发信任和机器自报；已过期历史仍可查看，不作为当前授权。
- POST `.../preview`：`confirm_uuid` + `proposal`，返回 `unsigned_preview` 与短期 `review_id`、依据和差异输入。能力交集仅根据已收到的本机策略自报预演；未知时不捏造交集，更不启用权限。
- POST `.../review-publish`：`confirm_uuid` + `review_id`，另带 Idempotency-Key / X-2FA-Code（启用时）；重新检查 owner/origin/step-up/当前机器身份及冻结撤销状态，在受保护事务内核对信任 generation/实际 active 签发键、预演截止，并沿用原 CAS/幂等/事务审计。冲突需刷新预演。

已有 `/publish` 为兼容既有受控工具保留相同 owner/同源/step-up/节点 gate/CAS/审计边界；它不接受 `review_id`，不表示已经通过新页面复核。新页面只使用 `review-publish`，前端显示不能替代服务端校验。

“复制为新版本草稿”只复制选定历史的两个监控参数及能力预演请求，再按当前 base 创建下一 revision，重新预演/二次验证/签名；不重放旧签名、不降低版本或恢复旧信任。发布成功只显示 publication 审计编号/摘要；候选接受与活动自报仍分别读取，不宣称应用成功。输入改变、节点切换、预演过期或竞争发布均撤销旧前端确认；相同预演的网络重试保留同一 Idempotency-Key。

升级顺序为 Hub 先、Agent 后。旧 Agent 未上报本机策略/基础参数时界面显示未知；新增自报字段不扩展权限。新 Agent 对旧 Hub 的严格旧活动报告入口可能被拒绝，不能因此降级认证或修改原候选 ACK。

F5 人工入口收尾：`config-trust` 和 `config-discard-progress` 使用独立的严格管理打开方式，任何 pending 都先拒绝，不能隐式修复上一操作；先 `config-check`，只有确切向前目标可 `config-recover`。只读诊断额外显示本地恢复 target/cursor、已计尝试、字节/页数、年龄及预算/信任/证据/末版复核状态；不读取网络或重置预算，“本地证据有效”不等于远端目标仍有效。配置策略最多32键、65536个历史pin且总文件最多8MiB，超过上限停住等待单独审查，不能忘记旧撤销键/历史来续命。

运行清单严格按 RuntimeManifest 的规范字段顺序编码；候选-only 模式省略 `apply_monitoring`，不要写显式 false（可选字段采用 omitempty）。独立 `fence_directory` 仍保留；活动模式使用 true。工具测量夹具已按此格式修正，正式解析边界未放宽。

预演还绑定读取时该节点的活动审计编号：已知本机策略/base参数、应用状态或报告身份在审批期间改变，最终事务要求重新预演；相同状态心跳不增审计，不因此反复失效。未报告的本地变化仍为未知，Hub不会据自报授予权限。
