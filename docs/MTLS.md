# PierOps mTLS Transport（P10.4，开发中）

执行者：Codex。P10.3 收尾基线为 `0396943`，远端 [CI Run #37](https://github.com/realLeoKnox/pierops/actions/runs/46154602185) 三项任务通过后开始本阶段。

## 当前实现与边界

`hub/internal/machine` 已实现持久化认证模式、独立认证 fence、机器审计、PKI/认证模式联合校验及只向限制方向的显式数据库恢复。已实现内部迁移 Grant、签发与待确认模式的同事务登记，以及首次 mTLS 确认事务；尚未接入 HTTP 路由。mTLS 监听器、Agent Transport、续期及 Identity Center 仍在开发。此文档后续随实际代码、测试和 DEVLOG 更新，不能作为当前生产可用声明。

## 认证模式与恢复边界

模式为 `legacy`、`migration_pending`、`mtls_only`、`suspended`、`revoked`。旧认证只允许 legacy/migration_pending；冻结和永久撤销拒绝，mtls_only 不允许自动返回旧认证。

`PIEROPS_IDENTITY_STATE_DIR`（默认 `./data/pierops-identity`）单独持久化，不属于 SQLite 备份或 PKI Generation。目录必须仅服务账户可访问，内部含 `layout-v1`、`.fence.lock`、`auth-fence.json`。文件 0600、目录 0700；跨进程变更串行化，文件与父目录 fsync。受限制的节点状态先写 fence，后提交 SQLite。若数据库提交失败或恢复了旧快照，二者不一致时拒绝认证；管理员只可将 fence 中的限制状态恢复到数据库，不能据此恢复旧 Token。

账本丢失、损坏、权限异常时拒绝认证。首次初始化在 marker 与账本提交之间中断也拒绝启动，需由管理员核实并恢复完整状态；不能删除 marker 或复制旧数据库来解除限制。宿主 root/同 UID 攻击者同时回滚数据库及全部独立状态仍超出该文件隔离保证，应保护宿主账号、备份与存储权限。

永久撤销不能通过状态恢复接口转回旧认证。机器身份状态与用户 RBAC、Ed25519 操作票据、本地策略及 Net-helper 授权分别校验。控制面身份撤权不会修改 WireGuard 数据平面。

## 首次确认与受控迁移（内部服务已实现，HTTP 尚未接入）

既有节点的迁移 Grant 由管理员服务在同一 SQLite 事务中从已有 `Client.UUID` 绑定；Agent HTTP schema 没有指定目标 UUID 的入口。模式切为 migration_pending，原 Token 暂保留监控身份。兑换仍验证原 Grant/CSR，机器待确认状态、证书签发登记、Grant 消费和机器审计处于同一事务。首次确认从证书取得 UUID，重新验证完整 PKI 登记后写入不可逆 mtls_only fence 并提交模式；不更新既有 Client 行，不重建 UUID，因此既有分组、授权和 Fabric 关联保持原标识。

新注册节点只在首次确认时创建原分配 UUID 的监控行。为兼容旧数据库的非空唯一 Token 列，行内保存随机不可用占位值，不返回 Agent；认证仍由模式与客户端证书决定。重复确认幂等，未获迁移 Grant 的普通登记证书不能接管已有 Legacy 节点。P10.3 已登记、尚无认证模式行的新节点可用原证书确认，前提是没有抢占已有监控行。

迁移 Grant 可在撤销或过期后重新授权；保留各次 Grant 记录和审计。因此旧 NodeUUID 唯一索引迁移为非唯一查询索引，Grant ID/凭证摘要继续唯一，单次兑换 CAS 不变。同一节点并发迁移只允许一份有效意图。已消费而未完成的迁移应首先用原密钥恢复；若需改用新密钥，管理员必须先撤销原签发证书，不能静默换钥。

确认时若 fence 已写、SQLite 失败，会拒绝旧认证及不一致的新认证；管理员执行限制方向的状态恢复后，原证书再次确认可完成未完成的监控行创建，不生成新身份。
