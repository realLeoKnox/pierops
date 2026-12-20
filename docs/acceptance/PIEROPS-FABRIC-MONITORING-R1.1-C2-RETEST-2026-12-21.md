# PierOps Fabric Monitoring R1.1 C2 定向补测报告

- 日期：2026-12-21（测试执行 2026-12-20 UTC）
- 被验提交：`c53cc629e7477e1a66658be4dd0d6d5d108050c9`
- 任务书：`docs/acceptance/FABRIC-MONITORING-R1.1-C2.md`（f5a4108）；本报告为 Leo 授权的定向补测，补齐此前补证报告中请求层 BLOCKED 的缺口
- 结论：**C2 请求层 PASS** —— 首轮正对照成立，隐藏并返回后至观察截止，两类 POST 客户端发起数均为 0，代理到达数亦为 0
- 未改源码、未合 main；隔离环境已清理；本报告先交 Leo，未推送

## 方法

隔离 Hub（默认镜像、真实前端、通知关闭、空库）+ 双成员星型网络（revision 8），预检快照 #1 samples 2/2。浏览器经计数代理访问：代理向 HTML 注入计数脚本（Hub 源码未改），包装 `fetch` + `XMLHttpRequest`，仅对两类目标 POST 记录客户端发起时间、结果（状态/失败/取消）与 `visibilitychange` 原始事件（`document.hidden` / `document.visibilityState`），信标由代理拦截落 JSONL、不转发 Hub；代理同时独立记录同两类 POST 的到达与响应时间，形成 client-initiated 与 proxy-arrival 双证。Service Worker 注册被桩掉，防止缓存外壳绕过注入。

## 时间线（2026-12-20 UTC）

| 时刻 | 事件 | 来源 |
|---|---|---|
| 18:10:32.065 | 计数脚本在 Fabric UI 页注入安装（visible） | 客户端信标 |
| 18:10:48.709 / .710 | 首轮开始：2 个 inspection POST 发起（visible） | 客户端信标 |
| 18:10:49.059 | 2 个 inspection 到达代理，响应均 200 | proxy-arrival / proxy-response |
| 18:10:49.777 / .952 | 2 个 inspection 客户端结果 200 ok | 客户端信标 |
| 18:10:50.542–.573 | 1 个 snapshots POST 到达代理并由客户端记录发起，响应 200 | 双证 |
| 18:10:50.556 | 快照 #2 服务端落库，members 2、samples 2、revision 8 | Hub API 回读 |
| 18:10:51.220 | snapshots 客户端结果 200 ok（首轮全部请求完成） | 客户端信标 |
| 18:11:06.785 | `visibilitychange` → visible（hidden=false） | 客户端信标 |
| 18:11:10.368 | `visibilitychange` → **hidden=true**（首次隐藏） | 客户端信标 |
| 18:11:15.301 | `visibilitychange` → hidden=true；浏览器观察同刻显示已停止提示 | 客户端信标 + 浏览器观察 |
| 18:11:31.354 | `visibilitychange` → **visible**（返回页面），未恢复巡检 | 客户端信标 + 浏览器观察 |
| 18:15:52 | 原定第二轮时刻（5 分钟间隔），无请求发出 | 浏览器观察 + 双证计数 |
| 18:16:52 | 观察截止（原定第二轮 +60 秒），无第二轮 | 浏览器观察 + 双证计数 |
| 18:17:43 | 页面 pagehide 信标（截止后），证明计数页面在截止时仍存活 | 客户端信标 |

注：浏览器观察的快照 #2 时刻为 18:10:52（页面显示），服务端 `created_at` 为 18:10:50.556，两者不混用；原定第二轮 18:15:52 按页面 5 分钟间隔计。客户端信标时间与代理接收时间差 <0.7 秒，不影响计数判定。

## 请求计数（按发起时间，含失败/取消/重试）

| 请求模板 | 第一轮实际发起数 | 隐藏至截止发起数 | 证据来源、覆盖时段与局限 |
|---|---|---|---|
| POST /api/admin/fabric/networks/:id/members/:uuid/inspection | **2**（均 200 ok） | **0** | client-initiated 信标 + proxy-arrival 双证；覆盖 18:10:32 注入起至 18:17:43 pagehide，含隐藏（18:11:10）至截止（18:16:52）全程 |
| POST /api/admin/fabric/networks/:id/snapshots | **1**（200 ok） | **0** | 同上 |

- 失败/取消/重试：全程无失败、取消或重试记录；3 个请求结果事件均为 200 ok。
- 迟到响应：无。首轮最后一个结果 18:10:51.220，早于首次隐藏 18:11:10.368 约 19 秒，隐藏后无任何首轮迟到响应。
- 代理到达数与客户端发起数一致（inspection 2、snapshots 1，全部在首轮），隐藏至截止 proxy-arrival 亦为 0。
- 局限：`visibilitychange` 信标不带页面路径，18:11:16 另有一个其他页面注入事件，单个可见性事件的页面归属靠时间窗与浏览器观察对照；但两类 POST 的客户端计数与代理到达双证均为全程连续记录，隐藏后为零不依赖单个可见性事件的归属。计数脚本只包装 fetch/XHR；巡检请求经 fetch 发出已由首轮正对照证明可被记录。

## 判定

按 C2 任务书：有首轮正对照（inspection 2、snapshots 1，均成功）、连续的客户端发起记录（注入至截止后 pagehide）、隐藏/返回时间线（原始 `visibilitychange`/`document.hidden` 事件，非仅停止提示），且两行后段均为 0 —— **请求层通过**。与原 C2 行为观察（页面停止、无新快照、返回不恢复）一致；服务端回读确认快照仅 #1（预检）与 #2（首轮），无新增落库。

## 清理确认（2026-12-20 18:18–18:20Z）

- 双机隔离 Agent/Helper、计数代理、TLS 代理、命名隧道连接器与快速隧道进程全部停止；隔离 Hub 容器与镜像删除（构建机镜像与源码目录同步删除）。
- pf9 接口、策略路由规则、pf9 nft 表删除；隔离目录删除；18091–18094 端口释放并逐项验证无残留。
- 命名隧道与对应 DNS 记录经现创最小权限临时令牌删除（隧道 `deleted_at` 已确认、活跃列表为 0、DNS 查询为 0），临时令牌用后销毁并验证。
- 本地 SSH 隧道监督进程、隔离凭据与 root CA 删除；文件站凭据副本 1 天过期自清。
- 双机现网 pierops-agent 均 active，pf0 未动，现网 Hub 未触碰。

## 证据索引

- `logs/C2-setup-*.log`：隔离环境搭建、预检采样门（快照 #1 samples 2/2）
- `logs/C2-retest-count-summary.log`：计数日志脱敏摘要（18:10:30 后事件 + 模板计数器）
- `logs/C2-retest-cleanup.log`：清理逐项验证记录
