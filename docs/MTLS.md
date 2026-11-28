# PierOps mTLS Transport（P10.4，开发中）

执行者：Codex。P10.3 收尾基线为 `0396943`，远端 [CI Run #37](https://github.com/realLeoKnox/pierops/actions/runs/46154602185) 三项任务通过后开始本阶段。

## 当前实现与边界

`hub/internal/machine` 已实现持久化认证模式、独立认证 fence、机器审计、PKI/认证模式联合校验及只向限制方向的显式数据库恢复。该模块尚未接入 HTTP 路由；mTLS 监听器、Agent Transport、续期、迁移确认和 Identity Center 仍在开发。此文档后续随实际代码、测试和 DEVLOG 更新，不能作为当前生产可用声明。

## 认证模式与恢复边界

模式为 `legacy`、`migration_pending`、`mtls_only`、`suspended`、`revoked`。旧认证只允许 legacy/migration_pending；冻结和永久撤销拒绝，mtls_only 不允许自动返回旧认证。

`PIEROPS_IDENTITY_STATE_DIR`（默认 `./data/pierops-identity`）单独持久化，不属于 SQLite 备份或 PKI Generation。目录必须仅服务账户可访问，内部含 `layout-v1`、`.fence.lock`、`auth-fence.json`。文件 0600、目录 0700；跨进程变更串行化，文件与父目录 fsync。受限制的节点状态先写 fence，后提交 SQLite。若数据库提交失败或恢复了旧快照，二者不一致时拒绝认证；管理员只可将 fence 中的限制状态恢复到数据库，不能据此恢复旧 Token。

账本丢失、损坏、权限异常时拒绝认证。首次初始化在 marker 与账本提交之间中断也拒绝启动，需由管理员核实并恢复完整状态；不能删除 marker 或复制旧数据库来解除限制。宿主 root/同 UID 攻击者同时回滚数据库及全部独立状态仍超出该文件隔离保证，应保护宿主账号、备份与存储权限。

永久撤销不能通过状态恢复接口转回旧认证。机器身份状态与用户 RBAC、Ed25519 操作票据、本地策略及 Net-helper 授权分别校验。控制面身份撤权不会修改 WireGuard 数据平面。
