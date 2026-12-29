# PierOps RC1 补测 R8 备份恢复（本地隔离）

- 日期：2026-12-29（Asia/Shanghai）
- 基线：`929e07d`（仓库 HEAD 核对为 `929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd`）
- 判定：**PASS（核心判据，本地隔离）**，附限制见末节。同点分域完整恢复（A+B+C）因素材缺失未证明，不在本判定内。
- 隔离方式：全程本机 loopback 随机端口；`PIEROPS_FABRIC_PAUSED=true`；默认构建（通知渠道编译关闭，`pierops_notifications` tag 未启用）；出站代理指向黑洞地址阻断外发；无正式节点接入；未连接任何远端机器，未覆盖现网库，未重置任何现网 Fence。隔离进程与临时密钥/库副本已清理。
- 构建：`make stub-frontend`（已有前端归档保留）后以本地 Go 构建 Hub / pierops-pki / Agent 三个二进制（`-trimpath -ldflags=-s -w`）。注：`/tmp` 空间不足曾使首次构建失败，改用工作区临时目录后成功；隔离运行目录须祖先目录无组/其他写权限（fence 安全检查），故运行目录放在权限收紧的临时目录下。

## 1. 兼容版本恢复读（backup-old.zip）

素材核对（仅登记判定所需信息）：zip 内仅 `komari.db`、`metrics.db`、`komari-backup-markup` 三项。主库只读核对：clients 4、users 3、operation_audits 304、pki 身份/证书/模式各 5（模式 mtls_only×4、revoked×1，fence_sequence 1/2/4/6/7）、证书 active×4/revoked×1、撤销水位 `last_seq=1`。

恢复实例（仅解包两库到隔离 `data/`，无 PKI/fence/票据私钥随包）：

| 项 | 结果 |
|---|---|
| 启动→`/api/install/status` 200 | 0.21s（三轮一致） |
| 启动→owner 登录（口令+2FA，程序内引用测试账号）200 | 0.47–0.51s |
| `GET /api/admin/dashboard/summary` | 200，total_nodes=4，online=0，offline=4 |
| `GET /api/admin/identity/nodes` | 200，5 个节点（见 §2） |
| `GET /api/admin/audit/events?limit=5` | 200，total=307（备份内 304 + 本轮登录等新事件） |
| `GET /api/admin/enrollment/grants` | 200，pki_enabled=false，grants=5 |
| `GET /api/admin/fabric/overview` | 200，paused=true，networks=1（恢复出的 Fabric 网络未被驱动） |
| 票据密钥 | 启动日志为 **generated**（新生成）：备份不含票据私钥，key_id 与原 Hub 不同，存量 Agent 运维票据不可用（符合 OPERATIONS.md 警告） |
| PKI | 启动日志 `Identity PKI is disabled`：备份不含 PKI 目录，mTLS 身份无法随包恢复 |

恢复中断时长口径：上表为进程启动到可登录读数的时间，不含构建与解包；库体积小（主库约 0.68MB），不代表生产规模恢复时长。

## 2. 旧库与独立水位/fence 不一致拒绝信任

### 2.1 真实素材场景：旧库 + 缺失 fence/PKI

§1 实例即此场景：DB 模式为 mtls_only/revoked 且 fence_sequence>0，但 fence 为新建空账本、PKI 未配置。结果：

- 5 个节点全部 `auth_mode=integrity_error`、`integrity_ok=false`；
- 证书状态：原 active×4 显示 `unavailable`，原 revoked×1 保持 `revoked`；
- 用恢复库中某 mtls_only 节点的 legacy token（程序内引用，未记录值）POST `/api/clients/v2/rpc` → **401 Unauthorized**，legacy 未复活；
- 管理面仍可登录读数（拒绝的是机器信任，不是把管理员锁在门外），与研究手册 §7.4 期望一致。

### 2.2 合成构造场景：旧库回滚 + 保留更新的撤销账本与 fence

按研究手册 §7.4 在隔离环境用产品操作构造（未改时钟、未降水位、未恢复旧私钥、未手改账本/fence）：

1. 新建隔离 Root→Issuing PKI、独立 ServerAuth（SAN 127.0.0.1）、Hub（mTLS 监听 loopback）与本地 TLS 管理代理；建 owner（随机口令，未记录）。
2. 两节点 grant→enroll→Agent mTLS 上线，均 `mtls_only`、`integrity_ok=true`、有连接。此时 DB 模式 fence_sequence=1/2，fence sequence=2，撤销账本尚不存在（无撤销发生），DB 水位无记录（视为 0）。
3. 停全部进程，复制 `komari.db`+`metrics.db` 为“旧库快照”。
4. 重启 Hub，产品操作推进独立状态：节点1 `revoke-cert` 200、节点2 `freeze` 200。推进后：DB 水位=1、账本 `last_seq=1`、fence sequence=3（节点2 suspended@3）。
5. 停 Hub，仅把 DB 换回旧快照（水位回到无记录、模式回到 mtls_only@1/2），保留当前 PKI 账本（last_seq=1）与 fence（sequence=3）。重启 Hub。

回滚后验证：

| 判据 | 结果 |
|---|---|
| 序号不一致可见 | DB 水位（无记录/0）< 账本 1；DB 模式 mtls_only@1/2 vs fence mtls_only@2 + suspended@3 |
| 管理面可见 | 节点2（被冻结）`integrity_error`/`integrity_ok=false`；节点1（证书被撤）模式与 fence 一致故 `integrity_ok=true`，但证书显示 `unavailable`（见限制 2） |
| 机器认证被拒 | 两台 Agent 以原证书重连均在 identity confirm 阶段被拒（TLS bad certificate），进程退出；Hub 侧 connections 为空。被撤销证书未因旧库显示 active 而复活，被冻结节点未恢复 |
| 新签发被拒 | 回滚后新建 Grant 返回 200（Grant 创建本身未被水位拦截），但 enroll 兑换失败（HTTP 401，Agent 退出码 1），未产生新身份 |
| 向前修复入口 | 未执行 reconcile；按研究手册 §7.4.6，账本回放无 HTTP/CLI 入口，旧库单独恢复终局为保持拒绝、改用同点完整备份——本轮行为与此一致，未做任何绕过 |

## 3. 分域备份完整性核对

结论仍成立：**内置备份不能替代分域备份。**

- 代码白名单（`hub/web/api/admin/backup_whitelist.go`）：`favicon.ico`、`font.ttf`、`theme/`、`plugin/`、`plguin-data/`（原文拼写）、`metrics.db`，外加 VACUUM INTO 的 `komari.db` 与 markup。不含票据私钥、fence（`pierops-identity/`）、终端录制、PKI 目录、撤销账本。
- 实测：恢复实例上 `GET /api/admin/download/backup` 200，zip 条目仍仅 `komari.db`、`metrics.db`、`komari-backup-markup`，与 backup-old.zip 一致。
- 后果已在 §1/§2.1 实证：仅靠内置备份恢复，票据 key_id 变化、PKI 禁用、全部节点 integrity_error、legacy 401——数据可读但机器信任不可恢复。完整恢复必须另行分域备份数据卷（含票据私钥与 fence）、在线 PKI 目录（含撤销账本）、ServerAuth，Root 私钥离线保管（OPERATIONS.md P10.4、研究手册 §7.1）。

## 4. 限制与未测

1. **同点分域完整恢复未证明**：现有素材只有内置备份 zip 与 ServerAuth/Root 材料，没有与该库同时间点的 PKI 目录、fence、票据私钥副本，无法构造 A+B+C 同点恢复并验证节点以原证书重连、key_id 不变。补齐路径：下一次隔离验收时在备份时刻同步留存数据卷、PKI 目录、ServerAuth 三域副本（加密、受限保存），再按研究手册 §7.2 在隔离端口恢复验证。
2. 回滚后节点1 `integrity_ok=true`（仅证书 unavailable）：水位不一致在身份列表的节点级完整性标志上不直接显形，靠证书状态与认证拒绝体现。运维判读时须同时看证书状态，不能只看 integrity_ok。
3. Grant 创建在水位不一致时仍成功、仅兑换被拒：会留下一个不可兑换的 pending Grant，属可接受的 fail-closed，但报告/手册判据应写“兑换被拒”而非“建 Grant 被拒”。
4. 合成场景 owner 未绑 2FA（隔离一次性账号）；真实素材场景 owner 登录含 2FA 已验证。敏感操作 2FA 不在本子项判据内。
5. 恢复时长为小库 loopback 实测，未测生产规模、WAL 恢复与 Agent 大规模重连风暴。
6. 全部状态被同一宿主 root 协调回滚到同一旧快照时本地机制无法自证——已声明边界（研究手册 §7.3），不在本判据内。

## 5. 与 CORE-PILOT 第一关的关系

第一关“出错可以恢复”要求隔离演练恢复读取并核对数据库兼容性、证书账本、Fence 水位与后台暂停、不用旧库覆盖现网：本轮均已在本地隔离完成（兼容读、账本/fence 不一致拒绝、Fabric paused=true）。但同点分域完整恢复（限制 1）仍是生产试点前应补齐的演练；本报告不构成上线批准。
