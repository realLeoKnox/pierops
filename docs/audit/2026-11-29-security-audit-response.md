# 2026-11-29 安全审计修复响应

基线：`4cad7fb` 收录的 [原审计](2026-11-29-security-audit-5f44461.md)，原审计对象 `5f44461`。原报告保留不改写。本响应区分实际修复、原论证修正和后续事项；不等同生产安全认证，不进入 P10.5。

## 已确认问题与本轮处置

| 项目 | 处置与证据 | 提交 |
| --- | --- | --- |
| H-1 密码存储 | 所有新写统一 Argon2id 64MiB/t3/p1、随机盐；旧 SHA-256/bcrypt 成功验证后 CAS 迁移，避免覆盖竞争改密；改密与本人会话撤销同事务。最多四个并行内存哈希，严格拒绝任意 PHC 成本参数。password/accounts/access race 回归 | `dbb7dd1` |
| H-2 RPC 放大 | 最多 32 条、逐项解码、整批预留预算后派发；POST 身份提取前做准入，IP/principal/全局调用配额，WS 同样计费；取消后不再派发。pkg/rpc、security、jsonrpc、router 回归 | `73cf25f` |
| M-1 二次验证 | SQL、令牌/配置、节点管理、文件写、Docker 写等统一补二次验证，覆盖 REST/HTTP RPC/WS；前端对明确缺码仅单请求重试一次，不重放批量、不跟随携码重定向。API Key 和未启用 2FA 的现有策略保留，不能把二次验证当 RBAC | `bec0f78` |
| M-2 Fabric | 保留编排/ACL 平台管理 owner 门，不扩大路由白名单；现状属于受限角色无法使用部分已声明权限及将来放权风险，不是已证实越权。ACL 修改只改期望状态，内核变更仍需显式 apply、逐节点授权及 Helper 验证。细粒度委派需单独完整设计，本轮不开放 | 保持现有门禁 |
| M-3 上传路径 | 规范 UUIDv4、固定 os.Root、安全目录/普通受限状态文件、原子保存；会话字段与 ID 验证必须先于到期删除。穿越/链接/空 JSON/合法恢复回归及既有 mTLS 跨节点测试保留 | `ee8e631` |
| M-4 登录 | IP/规范化用户名摘要/全局有界令牌桶、最多四个 HTTP 登录并发、正文上限/读取期限、统一失败与 dummy Argon2。不是持久账号锁定；重启会重置内存限额 | `dbb7dd1` |
| M-5 浏览器 | 主题切换和登出仅 POST，独立写入来源检查；分享 Cookie HttpOnly/Secure/SameSite=Lax，临时 Cookie 使用可信 HTTPS；前端同步适配 | `bec0f78` |
| M-6 启动配置 | Agent 诊断快照与 Hub 旧回包双端递归脱敏，URL 凭证删除，源运行配置不变；不增加原始凭证 reveal 接口。旧 Agent 未升级仍可能向 Hub 发送原始内容，但不再透传浏览器 | `e7b4bb9` |

## 低风险项

| 项目 | 状态 |
| --- | --- |
| L-1 比较 | `837fd4c`：相关 API Key、分享与自动发现密钥使用统一非空常量时间比较；长度不是秘密隐藏保证 |
| L-2 Legacy URL token | 保留兼容；mTLS 通道不发送 token，Legacy 敏感操作仍拒绝。Legacy 日志脱敏和迁移下线需后续独立安排，不标记关闭 |
| L-3 Cookie/代理 | `bec0f78`：可信代理/实际 TLS 决定 Secure，拒绝任意来源伪造 Scheme；没有迁移全部 Cookie 名到 __Host 前缀，避免无配套清理导致双 Cookie 混用 |
| L-4 OTP query/重放 | 补全每次敏感请求验证，不建立短期豁免；但现有 query 兼容和 TOTP 时间步重复使用仍存在。跨入口原子消费/客户端交互需独立改造，本轮不宣称解决 |
| L-5 主题 ZIP | `837fd4c`：预检拒绝穿越/特殊文件，固定普通权限；保留大小/数量上限。不是进程沙箱或安装事务化保证 |
| L-6 CI 供应链 | `837fd4c`：官方 checkout/setup-go tag 实时核对后固定完整 SHA；发布签名/来源证明尚未实现，本轮不发布 release |
| L-7 插件隔离 | 默认禁用；启用即受信 Hub 代码，owner/二次验证不构成插件沙箱。独立容器/进程隔离未实施 |
| L-8 SQL | owner 专属并补二次验证；仍有任意 SQL 管理能力，没有新增默认禁用开关或 SQL 文本审计（语句可能含敏感值），不标记关闭 |
| L-9 节点名 | `837fd4c`：限制 UTF-8、128 字节、控制及标记字符；原报告没有实际前端 XSS 证据，输入防御不能替代输出转义 |
| L-10 备份链接 | `837fd4c`：跳过符号链接/特殊文件，打开前后核对对象；防静态链接，不是隔离同权限恶意进程修改整个父目录树的完整沙箱 |
| L-11 遗留更新 | 已有硬禁止远程切换/自动更新入口保持；未因审计盲目移除依赖或进入 Legacy 下线阶段 |

## 对原报告技术论证的更正

- H-2：实际节点方法是 `common:getNodes`；原 `public:getNodes` 示例不可用。ping 聚合已有缓存，不能把十万条错误方法等同十万次实际聚合；无条数限制与调度放大仍成立，因此按完整调用资源预算修复。同步业务若不遵守上下文，Go 无法强制抢占单次调用，40 秒不是任意代码 CPU 截止。
- M-3：旧 JSON 解码能接受 `{}`/null，零值到期时间会被当作过期，而且到期删除发生在所有者核对之前。风险不局限于字段完整的“恰好过期会话”；新实现先校验结构与 ID。
- M-6：旧 token 不是全部节点的唯一凭据。mTLS 模式禁止 token，Legacy 不能通过敏感终端/运维入口；旧 token 的监控身份风险仍需管理，不能据此声称绕过 mTLS/Ed25519。
- CI 根因 C：产品 Serve 已删除旧 socket。夹具原来把崩溃遗留路径存在当作新进程 ready，属于就绪竞争，不能说产品必然无法绑定。历史修复提交分别为 `be594d7`（拒绝 drain）、`c9ca683`（管道等待）、`a99c7d9`（集成就绪）；报告写入的长数字是 workflow run ID，不是 Git 提交。
- 本轮保留每次 push/PR 的三节点 Linux netns 集成门禁，没有采用仅夜间运行或失败重试掩盖问题。

## 验证与运行边界

每一步真实验证见 DEVLOG 070–075；最终本地/远端结果在阶段交接补录，不预写 CI 成功。默认前端已执行固定上游 TypeScript/Vite/PWA 完整构建，并在真实 Chrome 合成服务检查 OTP 重试/主题 POST/批量不重放/重定向不带码；不等同真实 Hub 浏览器端到端验收。

升级必须先备份，再升 Hub 与 Agent。Argon2id 迁移后旧 Hub 不认识新摘要；不得仅切旧二进制并沿用新库。PKI 独立撤销账本与认证 fence 仍不得回滚，详见 OPERATIONS/MTLS。未操作正式 VPS，未生成生产 CA，未运行 Docker 引擎。测试凭据仅在临时目录/测试内存使用，不进入发布配置。

## 最终验证与交接（2026-11-29）

- 代码/响应基线 `44d373c730284b56e357a3250105afd70c6d19d6`：[CI #43](https://github.com/realLeoKnox/pierops/actions/runs/46225494793) 三项 job 已查询确认 completed/success，含 Linux 全量、核心 race、vet、格式/协议/公开历史检查、漏洞扫描、Fabric 三节点 Linux netns 集成。
- 本地 `make test-race vet fmt-check protocol-check`、Agent 全量、双模块 `make vuln`、原始 `make check-public` 通过。按同规则批量补查 73 个可达提交、46049 个历史文件项与当前树，零发现；此补充没有代替或改弱原始检查。Hub macOS 全量仅有已知两项平台失败，Linux CI 全量通过。
- 以该提交 Git archive 在独立临时目录构建 Linux amd64/arm64 Agent 与 Net-helper，Go 1.26.11、CGO=0、trimpath；ELF 架构核对通过。测试包在本地忽略目录 `bin/review/audit-44d373c.tar.gz`，包含完整源码归档、BUILD.json、说明及 SHA256SUMS，不含真实身份或配置；没有发布 release。Hub Dockerfile 与叠加部署示例保留，Docker 运行/VPS 验收仍待负责人测试。
- 本轮到此停止。M-2 不通过放宽 owner 门“修复”；低风险部分关闭/保留项按上表执行，等待独立审查，不推进 P10.5/P10.6/P11/P12。
