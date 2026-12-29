# C2 HTTP 入口（自签证书 HSTS 硬封锁绕行，脱敏）

- 时间：2026-12-28T23:53–23:55Z
- 现象：浏览器走 https://<M03-IP>（443 REDIRECT 到网关 25774）卡 NET::ERR_CERT_AUTHORITY_INVALID 硬封锁，无 Proceed。
- 方案 A（HTTP 入口）：M03 新增临时容器 `pierops-rc1-http-gateway`（caddy:2-alpine，--network host，监听 :80，配置 /tmp/rc1-http-gateway/Caddyfile），反代到现有网关 https://127.0.0.1:25774（tls_insecure_skip_verify、tls_server_name=<M03-IP>、header_up Host <M03-IP>）。网关 Basic Auth（gateops）保留，隔离测试环境可接受。
- Cookie 处理：Hub 登录 Set-Cookie 原带 `Secure; SameSite=Lax`，HTTP 下浏览器不会回送。代理 header_down 剥掉 `; Secure` 并去掉 Alt-Svc。实测登录后 cookie secure=False，fabric UI/API 正常。
- 踩坑：代理默认把 Host 改成上游 127.0.0.1，网关站点 https://<M03-IP>:25774 不匹配、返回空 200 且 Basic Auth 不触发；header_up Host 固定公网 IP 后恢复 401。
- 新入口（浏览器用）：
  - 登录：http://<M03-IP>/ （先过网关 Basic Auth，再 Hub 登录 rc1-owner+TOTP）
  - Fabric：http://<M03-IP>/api/admin/fabric/ui
- 外网验证（2026-12-28T23:54Z，本机出口直连）：
  - http://<M03-IP>/api/admin/fabric/ui 无认证 → 401 Basic Auth
  - 带 gate Basic Auth 未登录 → Hub 401 JSON；/ 与 /login → 200 登录页 HTML
  - HTTP 登录 rc1-owner+TOTP → 200，Set-Cookie 无 Secure
  - 登录后 fabric UI → 200 text/html 29237B；fabric networks API → 200
  - https://<M03-IP>（443 REDIRECT）仍 401，未动
- R9 清理追加：`docker rm -f pierops-rc1-http-gateway`、`rm -rf /tmp/rc1-http-gateway`，与 443 REDIRECT 规则一并清理。只动隔离 Hub，未碰业务容器。
