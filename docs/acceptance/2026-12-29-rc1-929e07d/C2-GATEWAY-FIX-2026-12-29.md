# C2 网关可达性修复（脱敏）

- 时间：2026-12-28T23:49–23:51Z
- 现象：C2 浏览器任务连 https://<M03-IP>:25774 得 ERR_CONNECTION_REFUSED（两个浏览器环境一致）；API 侧经隧道正常。
- M03 排查：网关容器 pierops-rc1-gateway-1 正常运行，0.0.0.0:25774->25774/tcp；ss 显示 0.0.0.0:25774 LISTEN；INPUT policy ACCEPT、无源 IP 白名单；Caddy 正常服务，证书 SAN=<M03-IP>、internal CA。外部 curl（本机出口）25774 无认证得 401 Basic Auth——M03 侧无故障。
- 根因：浏览器环境出口对 IP:25774 非标准端口连接被拒（ERR_CONNECTION_REFUSED 发生在浏览器侧，请求未达 M03；网关 DNAT 计数与日志无浏览器尝试记录）。
- 修复：M03 宿主加 nat REDIRECT 443->25774（443 原空闲，只动隔离 Hub 网关，未碰业务容器 cc-lab 等）：
  `iptables -t nat -A PREROUTING -p tcp --dport 443 -j REDIRECT --to-ports 25774`
  规则非持久化，R9 清理时删除：`iptables -t nat -D PREROUTING -p tcp --dport 443 -j REDIRECT --to-ports 25774`
- 外部验证（2026-12-28T23:50Z）：
  - https://<M03-IP>/ 无认证 → HTTP/2 401，WWW-Authenticate: Basic（Caddy 网关）
  - https://<M03-IP>/api/admin/fabric/ui 带 gate Basic Auth → Hub 401 JSON Unauthorized（已穿透网关，待 Hub 登录）
  - 25774 原入口仍正常。
- C2 浏览器入口改用 https://<M03-IP>/api/admin/fabric/ui（443，证书仍为 Caddy internal CA 自签，SAN IP 不变）。
