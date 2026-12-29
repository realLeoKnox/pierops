# PierOps RC1 现场补测报告（NOT TESTED 子项，脱敏）

- 基线：`929e07dd7f93a5c58a87a4526f14eb5e1e9d0cbd`；Agent 包外层/内层 SHA256SUMS 全过，BUILD.json 为 929e07d。
- 时间：2026-12-28 17:00–17:11 UTC。
- 环境：隔离 Hub 在 M03（仅经本地隧道 API 访问，未碰 M03 本机）；A=hk2、B=alice-hkg、C=hkstu 重新注册（新 UUID，`rc1-*-retest`），另在 B 上加一个 legacy 迁移测试实例。未部署现网、未合并、未发真实通知；notices 策略关闭、队列 0。Fabric `paused=false`（补测前即如此，进程级 `PIEROPS_FABRIC_PAUSED` 无法经 API 修改、M03 本机不在授权内）；patrol 计划已停用（remaining=0）作为恢复状态。hk2/hkstu 未见并行 netns 活动，Fabric 只用 pf0 隔离接口。
- 事故记录：A 首个 enroll token 因脚本 stdin 处理错误出现在本地工具输出中，已立即撤销该 grant 并重发（新 UUID），旧 token 未被兑换。
- 补测后状态：节点未清理（留待 R9）；operator/viewer 授权已恢复补测前原策略（逐条核对一致）；Fabric 三节点 committed revision 68（A 10.66.0.11 hub、B .12、C .23 spoke；旧 .1/.2/.3 地址隔离期不可复用），patrol 停用、notices 关闭。B 上额外残留：legacy 迁移实例（已转 mTLS，unit `pierops-agent-legacy`）、系统信任库中的 RC1 网关 CA（`/usr/local/share/ca-certificates/pierops-rc1-mgmt.crt`），R9 清理时一并处理。

| 编号 | 判定 | 证据（脱敏） |
|---|---|---|
| R1 旧 UUID 迁移 | PASS | 新建 legacy 节点（B 第二实例，token 模式，运维能力本机全开）：Hub 侧 `auth_mode=legacy`、`connections=['legacy']`、basic info 上报正常（监控通）；operator 已授控制权时 exec 403、fileList RPC -32050、terminal 握手 409（控制拒，原因均为 legacy 未报告 policy v3 票据支持）。owner 经 Identity Center 创建绑定原 UUID 的迁移 grant（`migration_reserved`）后模式转 `migration_pending`、legacy 监控仍连、exec 仍 403。在新空身份目录 enroll、切换 mTLS 配置后：UUID 不变、`mtls_only`、`connections=['mtls']`、integrity_ok；旧 legacy token 调 v2 RPC 返回 401（旧凭证失效）；迁移后 exec 成功（exit 0、uid=pierops、marker 命中）。审计含 `migration.start`→`enrollment.awaiting_mtls`→`auth.mtls_only`。 |
| R3 录制目录故障 | BLOCKED | 未能注入。录制目录由 Hub 进程环境 `PIEROPS_RECORDING_DIR`（默认 `./data/terminal-recordings`）决定，改指向不可用路径需重启 M03 隔离 Hub（本机不在授权内）或独立 Hub 实例；本地无 Go 工具链/Docker/Hub 候选产物，A/B/C 无 Go/Docker 且内存 425–966MB，不足以构建独立实例。正对照：本轮终端录制正常落库（completed，含字节数）。代码路径已核：`StartRecording` 失败时 `ForwardTerminal` 调 `suspendSession` 并写审计 `recording_start_failed`，不转发交互——但这只是代码证据，未现场证明。缺：M03 宿主通道改 env 重启隔离 Hub，或同版 Hub 二进制/镜像供独立实例。 |
| R3 登录会话撤销 | PASS | operator 终端会话打开并输出 marker 后，owner 经另一会话 `admin:getSessions`+`admin:deleteSession`（带 owner 2FA）撤销该 operator 登录会话：终端约 4.2s 被关闭；被撤销 cookie 后续 `access/self` 与 exec 均 401；带原 request_id 恢复握手 401；operator 重新登录正常。注：首次未带 2FA 调 getSessions 返回 -32041 `2FA code is required`，属预期。 |
| R3 request_id 恢复 | PASS | 终端设环境变量并输出 marker 后断开 WS，2s 后同会话带 `request_id` 重连（不带新 2FA）：恢复成功且 shell 变量连续（`AFTER_RECOVER_recovered42` 命中），证明同一 shell 会话。错误 request_id 握手 404；viewer（无 terminal.open）带该 request_id 握手 403。 |
| R4 预览令牌 | PASS | A 文件 preview-token 200（`expires_in=600`）；无登录会话经公开预览入口下载内容为 A；A 令牌用于 B 的 UUID 返回 401 且不泄露 A/B 内容；篡改令牌 401。viewer 令牌在撤销其 A `file.read` 后下载 403、不泄露，恢复授权后同一令牌再下载 200（下载时重查授权）。 |
| R4 延迟响应跨节点 | PASS（前端逻辑模拟+API 实测；真实浏览器 NOT TESTED） | 用 Node 加载仓库真实 `hub/web/platform/ops.js` + 假 DOM + 可控延迟 fetch 模拟 A→B→A：A 列表迟到不覆盖 B 行、B 列表后切回 A 正常；A 预览迟到不覆盖 B 预览；B 删除确认发出后切 A，删除请求只带 B 的 UUID、A 删除输入被清空、A 行与状态不被 B 删除结果污染——9 项全 PASS。API 实测：A/B 同名文件不同内容，删 A 后 B 内容完好，再删 B 与测试目录。局限：子代理无 live browser，未在真实浏览器验证渲染层。 |
| R7 拓扑改坏后 patrol disable | PASS | 复用网络 1 建三节点（删旧成员、.11/.12/.13 分配、keygen、12 条 ACL、apply committed revision 53；spoke→core、spoke→spoke ping 通）。patrol 启用 200（remaining=2）后改坏拓扑（A 角色 hub→spoke，plan ready=false「未指定核心节点」）：patrol 停用 200、remaining=0；坏拓扑下再启用 422 `star plan not ready for inspection`。恢复 hub 后第二变体：再启用 patrol、删除 C 成员、停用仍 200、remaining=0。审计 `network.patrol.configure` enabled/disabled 各两次留痕。恢复：C 以 .23 重新加入、ACL 补齐、apply committed revision 68，patrol 停用、notices 关闭。注：恢复 hub 角色那次 apply 曾 rolled_back（B 上 `wg set peer failed`），C 重新加入后 apply 成功；helper `allowed_uids` 初版配置未替换为 pierops uid 致 keygen 502，修正后正常（与上轮发现同类）。 |
| R6 现场真实续期 | NOT TESTED | 新证书 2026-12-28T17:02Z 起 72h，未到续期窗，未改时钟。Hub 最早接受续期（生命周期 40%）：2026-12-29T21:50Z 起；Agent 主动续期窗（45%–55%）：2026-12-30T01:26Z–08:38Z（A/B/C 及迁移节点相差数分钟）。`last_renewed_at` 均为空。最早可测时间：2026-12-30T01:26Z 后观察自动续期（序列号变化+重连），或 2026-12-29T21:50Z 后若有受支持的手动触发路径。 |

## 未闭环与下一步

- R3 录制目录故障 BLOCKED：需 M03 宿主通道（改 `PIEROPS_RECORDING_DIR` 指向不可用路径并重启隔离 Hub，测后恢复）或同版 Hub 产物起独立实例。
- R6 现场续期 NOT TESTED：2026-12-30T01:26Z 后可测，节点保持在线即可自然观察。
- R4 真实浏览器延迟渲染 NOT TESTED（前端逻辑模拟已过）。
- 节点与 B 上 legacy 实例/系统 CA 残留未清理，按计划 R9 统一处理；授权已恢复原策略，patrol 停用，notices 关闭。Fabric 进程级暂停（`PIEROPS_FABRIC_PAUSED`）当前为 false 且无法经 API 修改，如需恢复暂停须 M03 宿主操作。
- CORE-PILOT 第一关结论不变：仍不满足（R8、C2/netns、清理未闭环，另加上述 BLOCKED/NOT TESTED）。
