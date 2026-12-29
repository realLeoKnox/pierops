# R7 C2 浏览器计数 · 执行简报（待浏览器任务执行，脱敏）

- 基线：929e07d；证据编号建议：RC1-C2-20261229-01
- 现状核实（2026-12-28T23:44Z，API 只读）：隔离 Hub 在线、owner 登录 200；网络 1「rc1-fabric」revision 68、成员 3（A hub .11 / B spoke .12 / C spoke .23）、patrol remaining=0、notices 关闭、snapshots 共 3 份（均为首轮旧快照）。环境未动，R9 清理未执行（等 C2）。

## 阻塞说明

执行子代理无 live browser 工具，无法做页面操作与客户端发起计数。按判定铁律（RESEARCH-R7 §9）：只有服务端到达数不能证明浏览器未发起已取消请求，缺客户端记录必须记 BLOCKED，不许填 0。故 C2 须由父代理委托浏览器任务执行；本简报给出全部前置与步骤。R9 清理在 C2 完成前不执行，以免销毁待测环境。

## 浏览器任务前置

1. 入口：隔离 Hub 网关 https://<M03-IP>:25774（Caddy internal CA 自签，浏览器需接受证书警告或预置 state/caddy-root.crt）；网关 Basic Auth 用户 gateops，口令在 state/secrets/gate-password.txt；Hub 登录 rc1-owner，口令 state/secrets/owner-password.txt，TOTP 种子 state/secrets/totp-rc1-owner.txt（值不入报告）。
2. 页面：/api/admin/fabric/ui，选网络 1；「定时巡检 · 仅当前页面」在 patrolBox，间隔选 5 分钟、轮数 ≥2。
3. 两成员要求：任务书要求仅含两个有效成员的测试网络。现网络 3 成员。执行前由 API 侧删 C 成员并 re-apply（或新建双成员网络），确认 plan ready、预检全网核对 2/2 并保存预检快照作基线；记录新 revision。此步是 Fabric 写操作，须与浏览器窗口衔接后一次完成。
4. 计数双证：客户端包装 fetch+XMLHttpRequest（或 DevTools 网络记录）仅记两类 POST 的发起时间/结果与 visibilitychange 原始事件；代理侧独立记到达。两类路径：
   - POST /api/admin/fabric/networks/:id/members/:uuid/inspection
   - POST /api/admin/fabric/networks/:id/snapshots
5. 后台 patrol 保持停用（remaining=0 已确认），确认无其他测试页面访问。

## 步骤（任务书 C2）

1. 前台启动带采样巡检：首轮应发出 2 次 inspection + 1 次 snapshots，产生采样 2/2 快照，记录页面显示的下一轮时间。缺正对照本项无效。
2. 下一轮前切到另一页签，确认 visibilitychange 且 document.hidden=true；约 10 秒后返回，确认已停止、不自动恢复。
3. 自隐藏起至预计第二轮后至少 60 秒连续记录，不手动启动；按发起时间统计两路径客户端发起数与代理到达数，四计数均须为 0（取消/失败/重试算发起）；首轮迟到响应另记。截止后留页面存活证据。
4. 单独复验：隐藏时预览未返回、采样已发送两种情况，迟到预览不得触发检查、迟到采样不得触发保存。
5. 服务端回读 snapshots 列表作辅助证据（不替代计数）。

## C2 后

- 执行 R9 清理闭环（RC1-FINAL-2026-12-29.md R9 清单），逐机复查。
- 更新 RC1-FINAL 新版：R7 C2 判定、R9 判定、CORE-PILOT 第一关重评；R6 现场续期窗口 2026-12-30T01:26Z 未到，保持 NOT TESTED。
- 约束：不部署现网、不合并、不发真实通知、不碰 M01/M02/M04/hk1、证据脱敏、凭据不入报告。
